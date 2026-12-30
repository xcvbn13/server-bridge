mod capture;
mod convert;
mod encode;
mod ipc;

use std::os::fd::{AsRawFd, FromRawFd};
use std::os::unix::net::UnixStream;
use std::time::{Duration, Instant};

use capture::{wayland::WaylandCapture, x11::X11Capture, Capture};
use convert::FrameConverter;
use encode::{EncoderConfig, H264Encoder};
use ipc::{FrameHeader, FLAG_KEYFRAME};
use std::io::Write;

const IPC_FD: i32 = 3;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum Backend {
    Wayland,
    X11,
}

#[derive(Debug, Clone, PartialEq, Eq)]
struct Config {
    backend: Backend,
    fps: u32,
    bitrate_kbps: u32,
    crf: i32,
    scale: u32,
    gop: u32,
    threads: u32,
}

impl Config {
    fn parse(args: impl IntoIterator<Item = String>) -> Result<Self, String> {
        let mut cfg = Self {
            backend: Backend::Wayland,
            fps: 60,
            bitrate_kbps: 12000,
            crf: 20,
            scale: 100,
            gop: 120,
            threads: 4,
        };
        let mut backend_set = false;
        let mut iter = args.into_iter();
        while let Some(arg) = iter.next() {
            let mut value = || {
                iter.next()
                    .ok_or_else(|| format!("missing value for {arg}"))
            };
            match arg.as_str() {
                "--backend" => {
                    cfg.backend = match value()?.as_str() {
                        "wayland" => Backend::Wayland,
                        "x11" => Backend::X11,
                        other => return Err(format!("unknown backend {other}")),
                    };
                    backend_set = true;
                }
                "--fps" => cfg.fps = parse_num(&value()?, "--fps")?,
                "--bitrate" => cfg.bitrate_kbps = parse_num(&value()?, "--bitrate")?,
                "--crf" => cfg.crf = parse_num(&value()?, "--crf")?,
                "--scale" => cfg.scale = parse_num(&value()?, "--scale")?,
                "--gop" => cfg.gop = parse_num(&value()?, "--gop")?,
                "--threads" => cfg.threads = parse_num(&value()?, "--threads")?,
                other => return Err(format!("unknown argument {other}")),
            }
        }
        if !backend_set {
            return Err("--backend wayland|x11 is required".into());
        }
        if !(1..=120).contains(&cfg.fps) {
            return Err("fps out of range".into());
        }
        if !(10..=100).contains(&cfg.scale) {
            return Err("scale out of range".into());
        }
        if !(0..=51).contains(&cfg.crf) {
            return Err("crf out of range".into());
        }
        if !(100..=200_000).contains(&cfg.bitrate_kbps) {
            return Err("bitrate out of range".into());
        }
        if !(1..=3600).contains(&cfg.gop) {
            return Err("gop out of range".into());
        }
        if !(1..=64).contains(&cfg.threads) {
            return Err("threads out of range".into());
        }
        Ok(cfg)
    }
}

fn parse_num<T: std::str::FromStr>(raw: &str, name: &str) -> Result<T, String> {
    raw.parse::<T>()
        .map_err(|_| format!("invalid value for {name}: {raw}"))
}

fn main() {
    if let Err(err) = run() {
        eprintln!("server-bridge-capture: {err}");
        std::process::exit(1);
    }
}

fn run() -> Result<(), String> {
    let cfg = Config::parse(std::env::args().skip(1))?;
    let mut capturer: Box<dyn Capture> = match cfg.backend {
        Backend::Wayland => Box::new(WaylandCapture::new()?),
        Backend::X11 => Box::new(X11Capture::new()?),
    };
    let (src_width, src_height) = capturer.dimensions();
    let (out_width, out_height) = convert::output_size(src_width, src_height, cfg.scale);
    let mut converter = FrameConverter::new(src_width, src_height, out_width, out_height);
    let encoder_cfg = EncoderConfig {
        fps: cfg.fps,
        bitrate_kbps: cfg.bitrate_kbps,
        crf: cfg.crf,
        gop: cfg.gop,
        threads: cfg.threads,
    };
    let mut encoder = H264Encoder::new(&encoder_cfg, out_width, out_height)?;

    let mut stream = unsafe { UnixStream::from_raw_fd(IPC_FD) };
    stream
        .set_write_timeout(Some(Duration::from_secs(2)))
        .map_err(|e| format!("set IPC timeout: {e}"))?;
    let ipc_fd = stream.as_raw_fd();
    let mut key_requested = false;
    let mut ipc_buf = Vec::with_capacity(64);

    let start = Instant::now();
    let interval = Duration::from_secs_f64(1.0 / cfg.fps as f64);
    let keepalive = Duration::from_millis(1000);
    let mut next = start;
    let mut frame_buf = Vec::new();
    let mut prev_buf = Vec::new();
    let mut have_prev = false;
    let mut last_emit: Option<Instant> = None;
    let mut pts: i64 = 0;

    loop {
        let info = capturer.capture(&mut frame_buf)?;
        if info.width != src_width || info.height != src_height {
            return Err(format!(
                "capture size changed {}x{} -> {}x{}",
                src_width, src_height, info.width, info.height
            ));
        }
        let now = Instant::now();
        let changed = !have_prev || frame_buf.as_slice() != prev_buf.as_slice();
        let keepalive_due = last_emit
            .map(|t| now.duration_since(t) >= keepalive)
            .unwrap_or(true);

        let mut read_buf = [0u8; 64];
        let n = unsafe {
            libc::recv(
                ipc_fd,
                read_buf.as_mut_ptr().cast(),
                read_buf.len(),
                libc::MSG_DONTWAIT,
            )
        };
        if n == 0 {
            return Ok(());
        }
        if n > 0 {
            ipc_buf.extend_from_slice(&read_buf[..n as usize]);
            while let Some(pos) = ipc_buf
                .windows(4)
                .position(|w| w == ipc::REQUEST_KEYFRAME)
            {
                key_requested = true;
                ipc_buf.drain(..pos + 4);
            }
            if ipc_buf.len() > 64 {
                ipc_buf.drain(..ipc_buf.len() - 64);
            }
        } else {
            let err = std::io::Error::last_os_error();
            if !matches!(
                err.kind(),
                std::io::ErrorKind::WouldBlock | std::io::ErrorKind::Interrupted
            ) {
                return Err(format!("read IPC keyframe request: {err}"));
            }
        }

        if changed || keepalive_due || key_requested {
            let force_keyframe = !have_prev || keepalive_due || key_requested;
            let (y, u, v) = converter.convert(&frame_buf, info.stride, info.format)?;
            let encoded = encoder.encode(y, u, v, force_keyframe, pts)?;
            if let Some(frame) = encoded {
                if frame.data.len() > u32::MAX as usize {
                    return Err("encoded frame larger than IPC limit".into());
                }
                let header = FrameHeader {
                    flags: if frame.keyframe { FLAG_KEYFRAME } else { 0 },
                    width: out_width,
                    height: out_height,
                    payload_len: frame.data.len() as u32,
                    pts_us: now.duration_since(start).as_micros() as u64,
                };
                ipc::write_frame(&mut stream, header, &frame.data)
                    .map_err(|e| format!("write IPC frame: {e}"))?;
                stream.flush().ok();
                std::mem::swap(&mut frame_buf, &mut prev_buf);
                have_prev = true;
                last_emit = Some(now);
                pts += 1;
                key_requested = false;
            }
        }

        next += interval;
        let after = Instant::now();
        if next > after {
            std::thread::sleep(next - after);
        } else {
            next = after;
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_config() {
        let cfg = Config::parse(
            [
                "--backend",
                "x11",
                "--fps",
                "30",
                "--bitrate",
                "8000",
                "--crf",
                "18",
                "--scale",
                "50",
                "--gop",
                "60",
                "--threads",
                "2",
            ]
            .into_iter()
            .map(String::from),
        )
        .unwrap();
        assert_eq!(cfg.backend, Backend::X11);
        assert_eq!(cfg.fps, 30);
        assert_eq!(cfg.scale, 50);
        assert_eq!(cfg.bitrate_kbps, 8000);
        assert_eq!(cfg.crf, 18);
    }

    #[test]
    fn rejects_bad_config() {
        assert!(Config::parse(["--fps".to_string(), "30".to_string()]).is_err());
        assert!(Config::parse(
            ["--backend".to_string(), "x11".to_string(), "--fps".to_string(), "0".to_string()]
        )
        .is_err());
        assert!(Config::parse(
            ["--backend".to_string(), "x11".to_string(), "--scale".to_string(), "5".to_string()]
        )
        .is_err());
    }
}
