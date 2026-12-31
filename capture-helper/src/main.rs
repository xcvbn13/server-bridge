mod capture;
mod convert;
mod encode;
mod ipc;

use std::os::fd::{AsRawFd, FromRawFd};
use std::os::unix::net::UnixStream;
use std::sync::mpsc::{self, Receiver, Sender};
use std::time::{Duration, Instant};

use capture::{wayland::WaylandCapture, x11::X11Capture, Capture, FrameInfo};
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

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct PointerPos {
    x: u16,
    y: u16,
}

struct CapturedFrame {
    data: Vec<u8>,
    info: FrameInfo,
    captured_at: Instant,
    capture_time: Duration,
    force_keyframe: bool,
    idle_capture: bool,
    cursor: Option<PointerPos>,
}

struct CaptureControl {
    buf: Vec<u8>,
    idle: bool,
}

fn run() -> Result<(), String> {
    let cfg = Config::parse(std::env::args().skip(1))?;
    let mut capturer: Box<dyn Capture> = match cfg.backend {
        Backend::Wayland => Box::new(WaylandCapture::new()?),
        Backend::X11 => Box::new(X11Capture::new()?),
    };
    let (src_width, src_height) = capturer.dimensions();
    let (out_width, out_height) = convert::output_size(src_width, src_height, cfg.scale);
    let start = Instant::now();

    let read_stream = unsafe { UnixStream::from_raw_fd(IPC_FD) };
    let read_fd = read_stream.as_raw_fd();
    let write_fd = unsafe { libc::dup(IPC_FD) };
    if write_fd < 0 {
        return Err(format!(
            "duplicate IPC fd: {}",
            std::io::Error::last_os_error()
        ));
    }
    let write_stream = unsafe { UnixStream::from_raw_fd(write_fd) };
    write_stream
        .set_write_timeout(Some(Duration::from_secs(2)))
        .map_err(|e| format!("set IPC timeout: {e}"))?;

    let (ready_tx, ready_rx) = mpsc::sync_channel::<CapturedFrame>(1);
    let (free_tx, free_rx) = mpsc::channel::<CaptureControl>();
    free_tx
        .send(CaptureControl {
            buf: Vec::new(),
            idle: false,
        })
        .map_err(|_| "encoder buffer pool unavailable".to_string())?;

    let encoder_cfg = EncoderConfig {
        fps: cfg.fps,
        bitrate_kbps: cfg.bitrate_kbps,
        crf: cfg.crf,
        gop: cfg.gop,
        threads: cfg.threads,
    };
    let encoder_config = cfg.clone();
    let (init_tx, init_rx) = mpsc::channel::<Result<(), String>>();
    let encoder_handle = std::thread::spawn(move || -> Result<(), String> {
        let converter = FrameConverter::new(src_width, src_height, out_width, out_height);
        let encoder = match H264Encoder::new(&encoder_cfg, out_width, out_height) {
            Ok(encoder) => {
                let _ = init_tx.send(Ok(()));
                encoder
            }
            Err(err) => {
                let _ = init_tx.send(Err(err.clone()));
                return Err(err);
            }
        };
        encode_loop(
            encoder_config,
            converter,
            encoder,
            out_width,
            out_height,
            ready_rx,
            free_tx,
            write_stream,
            start,
        )
    });
    match init_rx.recv() {
        Ok(Ok(())) => {}
        Ok(Err(err)) => {
            let _ = encoder_handle.join();
            return Err(err);
        }
        Err(_) => {
            let _ = encoder_handle.join();
            return Err("encoder thread failed to start".into());
        }
    }

    let active_interval = Duration::from_secs_f64(1.0 / cfg.fps as f64);
    let idle_interval = Duration::from_secs_f64(1.0 / cfg.idle_fps as f64);
    // Wayland screencopy is paced by compositor commits; sleeping here drifts and misses frames.
    let native_pace = cfg.backend == Backend::Wayland && cfg.fps >= 60;
    let mut buf: Vec<u8> = Vec::new();
    let mut next = Instant::now();
    let mut idle = false;
    let mut key_requested = false;
    let mut pointer: Option<PointerPos> = None;
    let mut ipc_buf = Vec::with_capacity(64);

    let capture_result: Result<(), String> = loop {
        let interval = if idle { idle_interval } else { active_interval };
        let now = Instant::now();
        if next > now && !(native_pace && !idle) {
            std::thread::sleep(next - now);
        }
        let capture_start = Instant::now();
        let info = match capturer.capture(&mut buf) {
            Ok(info) => info,
            Err(err) => break Err(err),
        };
        let capture_time = capture_start.elapsed();
        if info.width != src_width || info.height != src_height {
            break Err(format!(
                "capture size changed {}x{} -> {}x{}",
                src_width, src_height, info.width, info.height
            ));
        }

        let mut read_buf = [0u8; 256];
        let n = unsafe {
            libc::recv(
                read_fd,
                read_buf.as_mut_ptr().cast(),
                read_buf.len(),
                libc::MSG_DONTWAIT,
            )
        };
        if n == 0 {
            break Ok(());
        }
        if n > 0 {
            ipc_buf.extend_from_slice(&read_buf[..n as usize]);
            apply_ipc(&mut ipc_buf, &mut key_requested, &mut pointer);
            if ipc_buf.len() > 4096 {
                ipc_buf.drain(..ipc_buf.len() - 4096);
            }
        } else {
            let err = std::io::Error::last_os_error();
            if !matches!(
                err.kind(),
                std::io::ErrorKind::WouldBlock | std::io::ErrorKind::Interrupted
            ) {
                break Err(format!("read IPC keyframe request: {err}"));
            }
        }

        let frame = CapturedFrame {
            data: std::mem::take(&mut buf),
            info,
            captured_at: capture_start,
            capture_time,
            force_keyframe: key_requested,
            idle_capture: idle,
            cursor: if cfg.backend == Backend::Wayland {
                pointer
            } else {
                None
            },
        };
        key_requested = false;
        if ready_tx.send(frame).is_err() {
            break Err("encoder stopped".into());
        }
        match free_rx.recv() {
            Ok(control) => {
                buf = control.buf;
                let after = Instant::now();
                if control.idle != idle {
                    idle = control.idle;
                    next = after + if idle { idle_interval } else { active_interval };
                } else {
                    next += interval;
                    if next <= after {
                        next = after;
                    }
                }
            }
            Err(_) => break Err("encoder stopped".into()),
        }
    };
    drop(ready_tx);
    let encoder_result = encoder_handle
        .join()
        .map_err(|_| "encoder thread panicked".to_string())?;
    match encoder_result {
        Err(err) => Err(err),
        Ok(()) => capture_result,
    }
}

fn apply_ipc(buf: &mut Vec<u8>, key_requested: &mut bool, pointer: &mut Option<PointerPos>) {
    loop {
        let key_pos = buf.windows(4).position(|w| w == ipc::REQUEST_KEYFRAME);
        let ptr_pos = buf.windows(4).position(|w| w == ipc::POINTER_EVENT);
        let (pos, is_pointer) = match (key_pos, ptr_pos) {
            (Some(k), Some(p)) if p < k => (p, true),
            (Some(k), Some(_)) => (k, false),
            (None, Some(p)) => (p, true),
            (Some(k), None) => (k, false),
            (None, None) => {
                if buf.len() > 3 {
                    buf.drain(..buf.len() - 3);
                }
                return;
            }
        };
        if pos > 0 {
            buf.drain(..pos);
        }
        if is_pointer {
            if buf.len() < ipc::POINTER_LEN {
                return;
            }
            let x = u16::from_le_bytes([buf[4], buf[5]]);
            let y = u16::from_le_bytes([buf[6], buf[7]]);
            *pointer = Some(PointerPos { x, y });
            buf.drain(..ipc::POINTER_LEN);
        } else {
            *key_requested = true;
            buf.drain(..4);
        }
    }
}

const CURSOR_MASK: i64 = 64;
const CURSOR_LEAD: i64 = 4;

fn cursor_mask(
    cursor: Option<PointerPos>,
    width: u32,
    height: u32,
) -> Option<(usize, usize, usize, usize)> {
    let cursor = cursor?;
    let w = width as i64;
    let h = height as i64;
    let cx = ((cursor.x as i64 * w + 32767) / 65535).clamp(0, w);
    let cy = ((cursor.y as i64 * h + 32767) / 65535).clamp(0, h);
    let x0 = (cx - CURSOR_LEAD).clamp(0, w) as usize;
    let y0 = (cy - CURSOR_LEAD).clamp(0, h) as usize;
    let x1 = (cx - CURSOR_LEAD + CURSOR_MASK).clamp(0, w) as usize;
    let y1 = (cy - CURSOR_LEAD + CURSOR_MASK).clamp(0, h) as usize;
    if x0 >= x1 || y0 >= y1 {
        None
    } else {
        Some((x0, y0, x1, y1))
    }
}

fn frames_differ(prev: &CapturedFrame, frame: &CapturedFrame) -> bool {
    let a = prev.data.as_slice();
    let b = frame.data.as_slice();
    if a.len() != b.len() {
        return true;
    }
    let width = frame.info.width as usize;
    let height = frame.info.height as usize;
    let stride = frame.info.stride;
    if width == 0
        || height == 0
        || stride < width * 4
        || stride != prev.info.stride
        || stride * height > a.len()
    {
        return a != b;
    }
    let mut rects = [None; 2];
    let mut rect_count = 0;
    for cursor in [prev.cursor, frame.cursor] {
        if let Some(rect) = cursor_mask(cursor, frame.info.width, frame.info.height) {
            rects[rect_count] = Some(rect);
            rect_count += 1;
        }
    }
    let row_bytes = width * 4;
    for y in 0..height {
        let row = y * stride;
        let mut spans = [(0usize, 0usize); 2];
        let mut span_count = 0;
        for rect in rects[..rect_count].iter().flatten() {
            let (x0, y0, x1, y1) = *rect;
            if y >= y0 && y < y1 {
                spans[span_count] = (x0 * 4, x1 * 4);
                span_count += 1;
            }
        }
        if span_count == 2 && spans[1].0 < spans[0].0 {
            spans.swap(0, 1);
        }
        let mut cursor = 0usize;
        for &(start, end) in spans[..span_count].iter() {
            if start > cursor && a[row + cursor..row + start] != b[row + cursor..row + start] {
                return true;
            }
            cursor = cursor.max(end);
        }
        if cursor < row_bytes && a[row + cursor..row + row_bytes] != b[row + cursor..row + row_bytes] {
            return true;
        }
    }
    false
}

fn encode_loop(
    cfg: Config,
    mut converter: FrameConverter,
    mut encoder: H264Encoder,
    out_width: u32,
    out_height: u32,
    ready_rx: Receiver<CapturedFrame>,
    free_tx: Sender<CaptureControl>,
    mut stream: UnixStream,
    start: Instant,
) -> Result<(), String> {
    let stats_enabled = std::env::var("WEBRTC_CAPTURE_STATS")
        .map(|v| matches!(v.to_ascii_lowercase().as_str(), "1" | "true" | "on" | "yes"))
        .unwrap_or(false);
    const IDLE_AFTER_UNCHANGED: u32 = 4;

    let mut prev: Option<CapturedFrame> = None;
    let mut idle = false;
    let mut unchanged_frames = 0u32;
    let mut last_emit: Option<Instant> = None;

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
        let frame = match ready_rx.recv() {
            Ok(frame) => frame,
            Err(_) => return Ok(()),
        };
        stat_captures += 1;
        stat_capture += frame.capture_time;
        if frame.idle_capture {
            stat_idle += 1;
        }

        let have_prev = prev.is_some();
        let changed = match prev.as_ref() {
            Some(previous) => frames_differ(previous, &frame),
            None => true,
        };
        let key_requested = frame.force_keyframe;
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
            let old_prev = prev.replace(frame);
            if let Some(old) = old_prev {
                let _ = free_tx.send(CaptureControl {
                    buf: old.data,
                    idle,
                });
            }
            let current = prev.as_ref().ok_or("missing current frame")?;
            let captured_at = current.captured_at;
            let keyframe_gap_due = last_emit
                .map(|t| captured_at.saturating_duration_since(t) >= Duration::from_secs(2))
                .unwrap_or(false);
            let force_keyframe = !have_prev || key_requested || keyframe_gap_due;
            let pts = (captured_at.duration_since(start).as_micros() * cfg.fps as u128
                / 1_000_000) as i64;
            let mut convert_time = Duration::ZERO;
            let encode_start = Instant::now();
            let encoded = encoder.encode_with(force_keyframe, pts, |y, ys, u, us, v, vs| {
                let t = Instant::now();
                let res = converter.convert_into(
                    &current.data,
                    current.info.stride,
                    current.info.format,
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
                if frame.len > u32::MAX as usize {
                    return Err("encoded frame larger than IPC limit".into());
                }
                let header = FrameHeader {
                    flags: if frame.keyframe { FLAG_KEYFRAME } else { 0 },
                    width: out_width,
                    height: out_height,
                    payload_len: frame.len as u32,
                    pts_us: captured_at.duration_since(start).as_micros() as u64,
                };
                ipc::write_frame(&mut stream, header, encoder.packet())
                    .map_err(|e| format!("write IPC frame: {e}"))?;
                stream.flush().ok();
                last_emit = Some(captured_at);
                stat_emitted += 1;
            } else {
                stat_skipped += 1;
            }
        } else {
            stat_skipped += 1;
            if let Some(old) = prev.replace(frame) {
                let _ = free_tx.send(CaptureControl {
                    buf: old.data,
                    idle,
                });
            }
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

    fn frame(width: u32, height: u32, stride: usize) -> CapturedFrame {
        CapturedFrame {
            data: vec![0; stride * height as usize],
            info: FrameInfo {
                width,
                height,
                stride,
                format: capture::PixelFormat::Bgra,
            },
            captured_at: Instant::now(),
            capture_time: Duration::ZERO,
            force_keyframe: false,
            idle_capture: false,
            cursor: None,
        }
    }

    #[test]
    fn frames_differ_checks_sampled_and_changed_rows() {
        let prev = frame(4, 17, 16);
        assert!(!frames_differ(&prev, &prev));
        let mut sampled = frame(4, 17, 16);
        sampled.data[0] = 1;
        assert!(frames_differ(&prev, &sampled));
        let mut unsampled = frame(4, 17, 16);
        unsampled.data[16] = 1;
        assert!(frames_differ(&prev, &unsampled));
    }

    #[test]
    fn frames_differ_ignores_cursor_only_changes() {
        let mut prev = frame(128, 128, 512);
        prev.cursor = Some(PointerPos { x: 16384, y: 16384 });
        prev.data[32 * 512 + 32 * 4] = 0xaa;
        let mut next = frame(128, 128, 512);
        next.cursor = Some(PointerPos { x: 49151, y: 49151 });
        next.data[96 * 512 + 96 * 4] = 0xbb;
        assert!(!frames_differ(&prev, &next));
        let mut content = next;
        content.data[10 * 512 + 10 * 4] = 0xcc;
        assert!(frames_differ(&prev, &content));
    }

    #[test]
    fn parses_pointer_and_keyframe_ipc() {
        let mut buf = Vec::new();
        let mut key = false;
        let mut pointer = None;
        let mut msg = ipc::pointer_event(1000, 2000).to_vec();
        msg.extend_from_slice(&ipc::REQUEST_KEYFRAME);
        msg.extend_from_slice(&ipc::pointer_event(3000, 4000));
        buf.extend_from_slice(&msg[..5]);
        apply_ipc(&mut buf, &mut key, &mut pointer);
        assert!(!key);
        assert_eq!(pointer, None);
        buf.extend_from_slice(&msg[5..]);
        apply_ipc(&mut buf, &mut key, &mut pointer);
        assert!(key);
        assert_eq!(pointer, Some(PointerPos { x: 3000, y: 4000 }));
        assert!(buf.is_empty());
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
