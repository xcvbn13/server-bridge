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
    idle_fps: u32,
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
            idle_fps: 10,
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
                "--idle-fps" => cfg.idle_fps = parse_num(&value()?, "--idle-fps")?,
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
        if cfg.idle_fps == 0 || cfg.idle_fps > cfg.fps {
            return Err("idle-fps out of range".into());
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

    let stats_enabled = std::env::var("WEBRTC_CAPTURE_STATS")
        .map(|v| matches!(v.to_ascii_lowercase().as_str(), "1" | "true" | "on" | "yes"))
        .unwrap_or(false);
    let active_interval = Duration::from_secs_f64(1.0 / cfg.fps as f64);
    let idle_interval = Duration::from_secs_f64(1.0 / cfg.idle_fps as f64);
    const IDLE_AFTER_UNCHANGED: u32 = 4;

    let start = Instant::now();
    let mut next = start;
    let mut idle = false;
    let mut unchanged_frames = 0u32;
    let mut frame_buf = Vec::new();
    let mut prev_buf = Vec::new();
    let mut have_prev = false;
    let mut last_emit: Option<Instant> = None;
    let mut pts: i64 = 0;

    let mut stat_start = Instant::now();
    let mut stat_cpu_start = process_cpu_time();
    let mut stat_captures = 0u64;
    let mut stat_emitted = 0u64;
    let mut stat_skipped = 0u64;
    let mut stat_idle = 0u64;
    let mut stat_capture = Duration::ZERO;
    let mut stat_convert = Duration::ZERO;
    let mut stat_encode = Duration::ZERO;

    loop {
        let capture_start = Instant::now();
        let info = capturer.capture(&mut frame_buf)?;
        stat_capture += capture_start.elapsed();
        stat_captures += 1;
        if idle {
            stat_idle += 1;
        }
        if info.width != src_width || info.height != src_height {
            return Err(format!(
                "capture size changed {}x{} -> {}x{}",
                src_width, src_height, info.width, info.height
            ));
        }
        let changed = !have_prev || frame_buf.as_slice() != prev_buf.as_slice();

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

        let was_idle = idle;
        if changed || key_requested {
            idle = false;
            unchanged_frames = 0;
        } else if !idle {
            unchanged_frames += 1;
            if unchanged_frames >= IDLE_AFTER_UNCHANGED {
                idle = true;
            }
        }

        if changed || key_requested {
            let now = Instant::now();
            let keyframe_gap_due = last_emit
                .map(|t| now.duration_since(t) >= Duration::from_secs(2))
                .unwrap_or(false);
            let force_keyframe = !have_prev || key_requested || keyframe_gap_due;
            let mut convert_time = Duration::ZERO;
            let encode_start = Instant::now();
            let encoded = encoder.encode_with(force_keyframe, pts, |y, ys, u, us, v, vs| {
                let t = Instant::now();
                let res = converter.convert_into(
                    &frame_buf,
                    info.stride,
                    info.format,
                    y,
                    ys,
                    u,
                    us,
                    v,
                    vs,
                );
                convert_time = t.elapsed();
                res
            })?;
            let total = encode_start.elapsed();
            stat_convert += convert_time;
            stat_encode += total.saturating_sub(convert_time);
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
                stat_emitted += 1;
            } else {
                stat_skipped += 1;
            }
        } else {
            stat_skipped += 1;
        }

        if stats_enabled && stat_start.elapsed() >= Duration::from_secs(5) {
            let stats_now = Instant::now();
            let elapsed = stats_now.duration_since(stat_start).as_secs_f64().max(0.001);
            let cpu_secs = process_cpu_time()
                .saturating_sub(stat_cpu_start)
                .as_secs_f64();
            let capture_ms = if stat_captures > 0 {
                stat_capture.as_secs_f64() * 1000.0 / stat_captures as f64
            } else {
                0.0
            };
            let convert_ms = if stat_emitted > 0 {
                stat_convert.as_secs_f64() * 1000.0 / stat_emitted as f64
            } else {
                0.0
            };
            let encode_ms = if stat_emitted > 0 {
                stat_encode.as_secs_f64() * 1000.0 / stat_emitted as f64
            } else {
                0.0
            };
            eprintln!(
                "server-bridge-capture stats: cpu_pct={:.1} capture_fps={:.1} encode_fps={:.1} emitted={} skipped={} idle_captures={} capture_ms={:.2} convert_ms={:.2} encode_ms={:.2}",
                cpu_secs * 100.0 / elapsed,
                stat_captures as f64 / elapsed,
                stat_emitted as f64 / elapsed,
                stat_emitted,
                stat_skipped,
                stat_idle,
                capture_ms,
                convert_ms,
                encode_ms
            );
            stat_start = stats_now;
            stat_cpu_start = process_cpu_time();
            stat_captures = 0;
            stat_emitted = 0;
            stat_skipped = 0;
            stat_idle = 0;
            stat_capture = Duration::ZERO;
            stat_convert = Duration::ZERO;
            stat_encode = Duration::ZERO;
        }

        let interval = if idle { idle_interval } else { active_interval };
        let after = Instant::now();
        if idle != was_idle {
            next = after + interval;
        } else {
            next += interval;
            if next <= after {
                next = after + interval;
            }
        }
        if next > after {
            std::thread::sleep(next - after);
        }
    }
}

fn process_cpu_time() -> Duration {
    let mut usage: libc::rusage = unsafe { std::mem::zeroed() };
    if unsafe { libc::getrusage(libc::RUSAGE_SELF, &mut usage) } != 0 {
        return Duration::ZERO;
    }
    let secs = usage.ru_utime.tv_sec as i64 + usage.ru_stime.tv_sec as i64;
    let usecs = usage.ru_utime.tv_usec as u64 + usage.ru_stime.tv_usec as u64;
    Duration::from_secs(secs.max(0) as u64) + Duration::from_micros(usecs)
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
                "--idle-fps",
                "5",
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
        assert_eq!(cfg.idle_fps, 5);
    }

    #[test]
    fn reads_process_cpu_time() {
        let first = process_cpu_time();
        let second = process_cpu_time();
        assert!(second >= first);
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
        assert!(Config::parse(
            ["--backend".to_string(), "x11".to_string(), "--fps".to_string(), "30".to_string(), "--idle-fps".to_string(), "60".to_string()]
        )
        .is_err());
    }
}
