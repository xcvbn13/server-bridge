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
    cursor_events: Vec<PointerPos>,
}

const CURSOR_MASK: i64 = 36;
const CURSOR_LEAD: i64 = 12;
const CURSOR_SHAPE_MAX_PIXELS: usize = 300;

#[derive(Default)]
struct CursorScrubber {
    recent: Vec<(PointerPos, u8)>,
    bg: Vec<u8>,
    known: Vec<u8>,
    shape: Vec<u8>,
    shape_candidate: Vec<u8>,
    candidate_pos: Option<PointerPos>,
    has_shape: bool,
    has_candidate: bool,
    width: u32,
    height: u32,
    stride: usize,
}

const CURSOR_HISTORY_TTL: u8 = 3;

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
    let mut cursor_events: Vec<PointerPos> = Vec::new();
    let mut ipc_buf = Vec::with_capacity(64);

    let capture_result: Result<(), String> = loop {
        let interval = if idle { idle_interval } else { active_interval };
        let now = Instant::now();
        if next > now && !(native_pace && !idle) {
            std::thread::sleep(next - now);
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
            apply_ipc(
                &mut ipc_buf,
                &mut key_requested,
                &mut pointer,
                &mut cursor_events,
            );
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
            cursor_events: if cfg.backend == Backend::Wayland {
                std::mem::take(&mut cursor_events)
            } else {
                Vec::new()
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

fn apply_ipc(
    buf: &mut Vec<u8>,
    key_requested: &mut bool,
    pointer: &mut Option<PointerPos>,
    cursor_events: &mut Vec<PointerPos>,
) {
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
            let pos = PointerPos { x, y };
            *pointer = Some(pos);
            cursor_events.push(pos);
            buf.drain(..ipc::POINTER_LEN);
        } else {
            *key_requested = true;
            buf.drain(..4);
        }
    }
}

fn cursor_pixel(cursor: PointerPos, width: u32, height: u32) -> (i64, i64) {
    let w = width as i64;
    let h = height as i64;
    (
        ((cursor.x as i64 * w + 32767) / 65535).clamp(0, w),
        ((cursor.y as i64 * h + 32767) / 65535).clamp(0, h),
    )
}

fn xcursor_shape(data: &[u8], target: u32) -> Option<Vec<u8>> {
    let read = |offset: usize| -> Option<u32> {
        Some(u32::from_le_bytes(data.get(offset..offset + 4)?.try_into().ok()?))
    };
    if data.get(0..4)? != b"Xcur" {
        return None;
    }
    let ntoc = read(12)? as usize;
    let mut best: Option<(u32, usize)> = None;
    for i in 0..ntoc {
        let pos = 16 + i * 12;
        let kind = read(pos)?;
        let subtype = read(pos + 4)?;
        let offset = read(pos + 8)? as usize;
        if kind != 0xfffd0002 || offset + 36 > data.len() {
            continue;
        }
        let diff = subtype.abs_diff(target);
        if best.map_or(true, |(d, _)| diff < d) {
            best = Some((diff, offset));
        }
    }
    let (_, offset) = best?;
    let width = read(offset + 16)? as usize;
    let height = read(offset + 20)? as usize;
    let xhot = read(offset + 24)? as i64;
    let yhot = read(offset + 28)? as i64;
    if width == 0 || height == 0 || width > 64 || height > 64 {
        return None;
    }
    let mut mask = vec![0u8; (CURSOR_MASK * CURSOR_MASK) as usize];
    let mut any = false;
    for y in 0..height {
        for x in 0..width {
            let off = offset + 36 + (y * width + x) * 4;
            let pixel = read(off)?;
            if pixel >> 24 == 0 {
                continue;
            }
            let sx = x as i64 - xhot + CURSOR_LEAD;
            let sy = y as i64 - yhot + CURSOR_LEAD;
            if (0..CURSOR_MASK).contains(&sx) && (0..CURSOR_MASK).contains(&sy) {
                mask[(sy * CURSOR_MASK + sx) as usize] = 1;
                any = true;
            }
        }
    }
    any.then_some(mask)
}

fn theme_cursor_shape() -> Option<Vec<u8>> {
    let theme = std::env::var("XCURSOR_THEME").unwrap_or_else(|_| "Adwaita".into());
    let size = std::env::var("XCURSOR_SIZE")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(24);
    let mut bases: Vec<std::path::PathBuf> = Vec::new();
    if let Ok(home) = std::env::var("HOME") {
        bases.push(std::path::PathBuf::from(&home).join(".icons"));
        bases.push(std::path::PathBuf::from(home).join(".local/share/icons"));
    }
    bases.push("/usr/share/icons".into());
    bases.push("/usr/local/share/icons".into());
    for base in bases {
        for name in ["left_ptr", "default"] {
            let path = base.join(&theme).join("cursors").join(name);
            if let Ok(data) = std::fs::read(path) {
                if let Some(mask) = xcursor_shape(&data, size) {
                    return Some(mask);
                }
            }
        }
    }
    None
}

fn cursor_mask(
    cursor: Option<PointerPos>,
    width: u32,
    height: u32,
) -> Option<(usize, usize, usize, usize)> {
    let cursor = cursor?;
    let w = width as i64;
    let h = height as i64;
    let (cx, cy) = cursor_pixel(cursor, width, height);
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

fn save_rect(
    src: &[u8],
    stride: usize,
    rect: (usize, usize, usize, usize),
) -> Vec<u8> {
    let (x0, y0, x1, y1) = rect;
    let row_bytes = (x1 - x0) * 4;
    let mut out = Vec::with_capacity(row_bytes * (y1 - y0));
    for y in y0..y1 {
        let start = y * stride + x0 * 4;
        out.extend_from_slice(&src[start..start + row_bytes]);
    }
    out
}

fn restore_rect(
    dst: &mut [u8],
    stride: usize,
    rect: (usize, usize, usize, usize),
    src: &[u8],
) {
    let (x0, y0, x1, y1) = rect;
    let row_bytes = (x1 - x0) * 4;
    for y in y0..y1 {
        let start = y * stride + x0 * 4;
        let patch = (y - y0) * row_bytes;
        dst[start..start + row_bytes].copy_from_slice(&src[patch..patch + row_bytes]);
    }
}

fn save_known(known: &[u8], width: usize, rect: (usize, usize, usize, usize)) -> Vec<u8> {
    let (x0, y0, x1, y1) = rect;
    let mut out = Vec::with_capacity((x1 - x0) * (y1 - y0));
    for y in y0..y1 {
        let start = y * width + x0;
        out.extend_from_slice(&known[start..start + (x1 - x0)]);
    }
    out
}

fn restore_known(
    known: &mut [u8],
    width: usize,
    rect: (usize, usize, usize, usize),
    src: &[u8],
) {
    let (x0, y0, x1, y1) = rect;
    for y in y0..y1 {
        let start = y * width + x0;
        let patch = (y - y0) * (x1 - x0);
        known[start..start + (x1 - x0)].copy_from_slice(&src[patch..patch + (x1 - x0)]);
    }
}

fn read_pixel(data: &[u8], stride: usize, x: usize, y: usize) -> [u8; 4] {
    let start = y * stride + x * 4;
    [
        data[start],
        data[start + 1],
        data[start + 2],
        data[start + 3],
    ]
}

fn inpaint_unknown(
    frame: &mut CapturedFrame,
    known: &[u8],
    rect: (usize, usize, usize, usize),
) {
    let (x0, y0, x1, y1) = rect;
    let width = frame.info.width as usize;
    let stride = frame.info.stride;
    for y in y0..y1 {
        for x in x0..x1 {
            if known[y * width + x] != 0 {
                continue;
            }
            let mut left = None;
            let mut lx = x;
            while lx > 0 {
                lx -= 1;
                if known[y * width + lx] != 0 {
                    left = Some((lx, read_pixel(&frame.data, stride, lx, y)));
                    break;
                }
            }
            let mut right = None;
            let mut rx = x + 1;
            while rx < width {
                if known[y * width + rx] != 0 {
                    right = Some((rx, read_pixel(&frame.data, stride, rx, y)));
                    break;
                }
                rx += 1;
            }
            let start = y * stride + x * 4;
            match (left, right) {
                (Some((lx, l)), Some((rx, r))) => {
                    let dl = (x - lx) as u32;
                    let dr = (rx - x) as u32;
                    let sum = dl + dr;
                    for c in 0..4 {
                        let value = (l[c] as u32 * dr + r[c] as u32 * dl) / sum;
                        frame.data[start + c] = value as u8;
                    }
                }
                (Some((_, l)), None) => {
                    frame.data[start..start + 4].copy_from_slice(&l);
                }
                (None, Some((_, r))) => {
                    frame.data[start..start + 4].copy_from_slice(&r);
                }
                (None, None) => {}
            }
        }
    }
}

impl CursorScrubber {
    fn remember(&mut self, cursor: PointerPos) {
        if let Some(entry) = self.recent.iter_mut().find(|(pos, _)| *pos == cursor) {
            entry.1 = CURSOR_HISTORY_TTL;
        } else {
            if self.recent.len() >= 64 {
                self.recent.remove(0);
            }
            self.recent.push((cursor, CURSOR_HISTORY_TTL));
        }
    }

    fn ensure(&mut self, frame: &CapturedFrame) {
        let width = frame.info.width;
        let height = frame.info.height;
        let stride = frame.info.stride;
        if self.width != width
            || self.height != height
            || self.stride != stride
            || self.bg.len() != frame.data.len()
            || self.known.len() != width as usize * height as usize
        {
            self.width = width;
            self.height = height;
            self.stride = stride;
            self.bg = vec![0; frame.data.len()];
            self.known = vec![0; width as usize * height as usize];
        }
        if self.shape.len() != (CURSOR_MASK * CURSOR_MASK) as usize {
            self.shape = vec![0; (CURSOR_MASK * CURSOR_MASK) as usize];
            self.shape_candidate = vec![0; (CURSOR_MASK * CURSOR_MASK) as usize];
            self.has_shape = false;
            self.has_candidate = false;
            self.candidate_pos = None;
            if let Some(mask) = theme_cursor_shape() {
                self.shape = mask;
                self.has_shape = true;
            }
        }
    }

    fn shape_protects(&self, index: usize) -> bool {
        self.shape[index] != 0
            || (self.has_candidate && self.shape_candidate[index] != 0)
    }

    fn learn_shape(&mut self, frame: &CapturedFrame, pos: PointerPos) {
        let width = frame.info.width as usize;
        let height = frame.info.height as usize;
        let stride = frame.info.stride;
        let (cx, cy) = cursor_pixel(pos, frame.info.width, frame.info.height);
        let mut mask = vec![0u8; (CURSOR_MASK * CURSOR_MASK) as usize];
        let mut known_count = 0usize;
        let mut changed = 0usize;
        for sy in 0..CURSOR_MASK {
            let y = cy - CURSOR_LEAD + sy;
            if y < 0 || y >= height as i64 {
                continue;
            }
            for sx in 0..CURSOR_MASK {
                let x = cx - CURSOR_LEAD + sx;
                if x < 0 || x >= width as i64 {
                    continue;
                }
                let px = x as usize;
                let py = y as usize;
                if self.known[py * width + px] == 0 {
                    continue;
                }
                known_count += 1;
                let start = py * stride + px * 4;
                let a = &self.bg[start..start + 4];
                let b = &frame.data[start..start + 4];
                if a[0].abs_diff(b[0]) > 4
                    || a[1].abs_diff(b[1]) > 4
                    || a[2].abs_diff(b[2]) > 4
                {
                    mask[(sy * CURSOR_MASK + sx) as usize] = 1;
                    changed += 1;
                }
            }
        }
        if known_count < 100 || changed == 0 || changed > CURSOR_SHAPE_MAX_PIXELS {
            self.has_candidate = false;
            self.candidate_pos = None;
            return;
        }
        let distinct = self.candidate_pos.map_or(false, |candidate_pos| candidate_pos != pos);
        if self.has_candidate && mask == self.shape_candidate && (distinct || !self.has_shape) {
            self.shape = mask;
            self.has_shape = true;
            self.has_candidate = false;
            self.candidate_pos = None;
        } else {
            self.shape_candidate = mask;
            self.has_candidate = true;
            self.candidate_pos = Some(pos);
        }
    }

    fn rect_changed_outside_shape(
        &self,
        frame: &CapturedFrame,
        rect: (usize, usize, usize, usize),
        pos: PointerPos,
    ) -> bool {
        let (x0, y0, x1, y1) = rect;
        let width = frame.info.width as usize;
        let stride = frame.info.stride;
        let (cx, cy) = cursor_pixel(pos, frame.info.width, frame.info.height);
        for y in y0..y1 {
            for x in x0..x1 {
                let sx = x as i64 - (cx - CURSOR_LEAD);
                let sy = y as i64 - (cy - CURSOR_LEAD);
                if (0..CURSOR_MASK).contains(&sx) && (0..CURSOR_MASK).contains(&sy) {
                    if self.shape_protects((sy * CURSOR_MASK + sx) as usize) {
                        continue;
                    }
                }
                if self.known[y * width + x] == 0 {
                    continue;
                }
                let start = y * stride + x * 4;
                let a = &self.bg[start..start + 4];
                let b = &frame.data[start..start + 4];
                if a[0].abs_diff(b[0]) > 4
                    || a[1].abs_diff(b[1]) > 4
                    || a[2].abs_diff(b[2]) > 4
                {
                    return true;
                }
            }
        }
        false
    }

    fn scrub_shaped(&mut self, frame: &mut CapturedFrame) {
        let width = frame.info.width as usize;
        let mut items = Vec::new();
        let mut seen: Vec<PointerPos> = Vec::new();
        for &(pos, _) in &self.recent {
            if seen.contains(&pos) {
                continue;
            }
            seen.push(pos);
            let Some(rect) = cursor_mask(Some(pos), frame.info.width, frame.info.height) else {
                continue;
            };
            let changed = self.rect_changed_outside_shape(frame, rect, pos);
            let bg = save_rect(&self.bg, self.stride, rect);
            let known = save_known(&self.known, width, rect);
            items.push((pos, rect, changed, bg, known));
        }
        self.bg.copy_from_slice(&frame.data);
        self.known.fill(1);
        for (pos, rect, changed, bg, known) in &items {
            let (cx, cy) = cursor_pixel(*pos, frame.info.width, frame.info.height);
            let (x0, y0, x1, y1) = *rect;
            let row = x1 - x0;
            for index in 0..self.shape.len() {
                if !self.shape_protects(index) {
                    continue;
                }
                let sx = index as i64 % CURSOR_MASK;
                let sy = index as i64 / CURSOR_MASK;
                let x = cx - CURSOR_LEAD + sx;
                let y = cy - CURSOR_LEAD + sy;
                if x < 0
                    || y < 0
                    || x >= frame.info.width as i64
                    || y >= frame.info.height as i64
                {
                    continue;
                }
                let px = x as usize;
                let py = y as usize;
                if px < x0 || px >= x1 || py < y0 || py >= y1 {
                    continue;
                }
                let local = (py - y0) * row + (px - x0);
                let dst = py * width + px;
                let dst_off = py * self.stride + px * 4;
                let src_off = local * 4;
                if self.shape[index] != 0 {
                    if !changed && known[local] != 0 {
                        self.bg[dst_off..dst_off + 4].copy_from_slice(&bg[src_off..src_off + 4]);
                        self.known[dst] = 1;
                    } else {
                        self.known[dst] = 0;
                    }
                } else {
                    self.bg[dst_off..dst_off + 4].copy_from_slice(&bg[src_off..src_off + 4]);
                    self.known[dst] = known[local];
                }
            }
        }
        for (pos, rect, _, _, _) in &items {
            let (cx, cy) = cursor_pixel(*pos, frame.info.width, frame.info.height);
            let (x0, y0, x1, y1) = *rect;
            for index in 0..self.shape.len() {
                if self.shape[index] == 0 {
                    continue;
                }
                let sx = index as i64 % CURSOR_MASK;
                let sy = index as i64 / CURSOR_MASK;
                let x = cx - CURSOR_LEAD + sx;
                let y = cy - CURSOR_LEAD + sy;
                if x < 0
                    || y < 0
                    || x >= frame.info.width as i64
                    || y >= frame.info.height as i64
                {
                    continue;
                }
                let px = x as usize;
                let py = y as usize;
                if px < x0 || px >= x1 || py < y0 || py >= y1 {
                    continue;
                }
                if self.known[py * width + px] != 0 {
                    let start = py * frame.info.stride + px * 4;
                    frame.data[start..start + 4]
                        .copy_from_slice(&self.bg[start..start + 4]);
                }
            }
        }
        for (_, rect, _, _, _) in &items {
            inpaint_unknown(frame, &self.known, *rect);
        }
    }

    fn rect_dynamic(
        &self,
        frame: &CapturedFrame,
        rect: (usize, usize, usize, usize),
    ) -> bool {
        let (x0, y0, x1, y1) = rect;
        let width = frame.info.width as usize;
        let stride = frame.info.stride;
        let mut total = 0u32;
        let mut changed = 0u32;
        for y in y0..y1 {
            for x in x0..x1 {
                if self.known[y * width + x] == 0 {
                    continue;
                }
                total += 1;
                let start = y * stride + x * 4;
                let a = &self.bg[start..start + 4];
                let b = &frame.data[start..start + 4];
                if a[0].abs_diff(b[0]) > 4
                    || a[1].abs_diff(b[1]) > 4
                    || a[2].abs_diff(b[2]) > 4
                {
                    changed += 1;
                }
            }
        }
        total > 0 && changed * 100 >= total * 55
    }

    fn candidate_rects(&self, width: u32, height: u32) -> Vec<(usize, usize, usize, usize)> {
        let mut rects = Vec::new();
        for (pos, _) in &self.recent {
            if let Some(rect) = cursor_mask(Some(*pos), width, height) {
                if !rects.contains(&rect) {
                    rects.push(rect);
                }
            }
        }
        rects
    }

    // Learn clean background pixels outside the recent cursor path, then
    // replace the soft cursor rendered by Wayfire from that background.
    fn scrub(&mut self, frame: &mut CapturedFrame) {
        for entry in &mut self.recent {
            entry.1 = entry.1.saturating_sub(1);
        }
        self.recent.retain(|(_, ttl)| *ttl > 0);
        if let Some(cursor) = frame.cursor {
            self.remember(cursor);
        }
        for i in 0..frame.cursor_events.len() {
            self.remember(frame.cursor_events[i]);
        }
        if self.recent.is_empty() {
            return;
        }
        self.ensure(frame);
        let current = frame
            .cursor
            .or_else(|| frame.cursor_events.last().copied());
        if let Some(pos) = current {
            self.learn_shape(frame, pos);
        }
        if self.has_shape {
            self.scrub_shaped(frame);
            return;
        }
        let rects = self.candidate_rects(frame.info.width, frame.info.height);
        if rects.is_empty() {
            return;
        }
        let dynamic: Vec<bool> = rects
            .iter()
            .map(|&rect| self.rect_dynamic(frame, rect))
            .collect();
        let saved: Vec<_> = rects
            .iter()
            .map(|&rect| {
                (
                    rect,
                    save_rect(&self.bg, self.stride, rect),
                    save_known(&self.known, self.width as usize, rect),
                )
            })
            .collect();
        self.bg.copy_from_slice(&frame.data);
        self.known.fill(1);
        for ((rect, bg, known), dynamic) in saved.into_iter().zip(dynamic) {
            restore_rect(&mut self.bg, self.stride, rect, &bg);
            restore_known(&mut self.known, self.width as usize, rect, &known);
            if dynamic {
                let width = self.width as usize;
                for y in rect.1..rect.3 {
                    self.known[y * width + rect.0..y * width + rect.2].fill(0);
                }
            }
        }
        let width = frame.info.width as usize;
        for &rect in &rects {
            let (x0, y0, x1, y1) = rect;
            for y in y0..y1 {
                for x in x0..x1 {
                    if self.known[y * width + x] == 0 {
                        continue;
                    }
                    let start = y * self.stride + x * 4;
                    frame.data[start..start + 4]
                        .copy_from_slice(&self.bg[start..start + 4]);
                }
            }
        }
        for &rect in &rects {
            inpaint_unknown(frame, &self.known, rect);
        }
        self.bg.copy_from_slice(&frame.data);
        self.known.fill(1);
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
    let row_bytes = width * 4;
    for y in 0..height {
        let row = y * stride;
        if a[row..row + row_bytes] != b[row..row + row_bytes] {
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
    let mut scrubber = CursorScrubber::default();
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
        let mut frame = match ready_rx.recv() {
            Ok(frame) => frame,
            Err(_) => return Ok(()),
        };
        stat_captures += 1;
        stat_capture += frame.capture_time;
        if frame.idle_capture {
            stat_idle += 1;
        }

        if cfg.backend == Backend::Wayland {
            scrubber.scrub(&mut frame);
        }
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
            let have_prev = prev.is_some();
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
            cursor_events: Vec::new(),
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
    fn scrubs_cursor_from_unknown_stationary_and_moved_frames() {
        let width = 128u32;
        let height = 128u32;
        let stride = 512usize;
        let cursor = 0xeeu8;
        let p0 = PointerPos { x: 16384, y: 16384 };
        let p1 = PointerPos { x: 49151, y: 49151 };

        let mut first = frame(width, height, stride);
        first.data.fill(0x10);
        first.cursor = Some(p1);
        first.data[100 * stride + 100 * 4] = cursor;

        let mut scrubber = CursorScrubber::default();
        scrubber.scrub(&mut first);
        assert_eq!(first.data[100 * stride + 100 * 4], 0x10);

        let mut stationary = frame(width, height, stride);
        stationary.data.fill(0x10);
        stationary.cursor = Some(p1);
        stationary.data[100 * stride + 100 * 4] = cursor;
        stationary.data[10 * stride + 10 * 4] = 0x77;
        scrubber.scrub(&mut stationary);
        assert_eq!(stationary.data[100 * stride + 100 * 4], 0x10);
        assert_eq!(stationary.data[10 * stride + 10 * 4], 0x77);

        let mut moved = frame(width, height, stride);
        moved.data.fill(0x10);
        moved.cursor = Some(p0);
        moved.data[40 * stride + 40 * 4] = cursor;
        scrubber.scrub(&mut moved);
        assert_eq!(moved.data[40 * stride + 40 * 4], 0x10);
    }

    #[test]
    fn scrubs_all_cursor_events_from_the_same_capture() {
        let width = 128u32;
        let height = 128u32;
        let stride = 512usize;
        let cursor = 0xeeu8;
        let mid = PointerPos { x: 16384, y: 16384 };
        let end = PointerPos { x: 49151, y: 49151 };

        let mut frame = self::frame(width, height, stride);
        frame.data.fill(0x10);
        frame.cursor = Some(end);
        frame.cursor_events = vec![mid, end];
        frame.data[40 * stride + 40 * 4] = cursor;

        let mut scrubber = CursorScrubber {
            recent: vec![(mid, CURSOR_HISTORY_TTL)],
            ..Default::default()
        };
        scrubber.scrub(&mut frame);
        assert_eq!(frame.data[40 * stride + 40 * 4], 0x10);
    }

    #[test]
    fn refreshes_changed_content_under_recent_cursor_rects() {
        let width = 128u32;
        let height = 128u32;
        let stride = 512usize;
        let p0 = PointerPos { x: 16384, y: 16384 };
        let p1 = PointerPos { x: 49151, y: 49151 };

        let mut scrubber = CursorScrubber::default();
        let mut base = self::frame(width, height, stride);
        base.data.fill(0x10);
        base.cursor = Some(p0);
        scrubber.scrub(&mut base);

        let mut changed = self::frame(width, height, stride);
        changed.data.fill(0x80);
        changed.cursor = Some(p1);
        changed.data[100 * stride + 100 * 4] = 0xee;
        scrubber.scrub(&mut changed);
        assert_eq!(changed.data[100 * stride + 100 * 4], 0x80);
    }

    #[test]
    fn preserves_changed_content_outside_learned_cursor_shape() {
        let width = 128u32;
        let height = 128u32;
        let stride = 512usize;
        let p0 = PointerPos { x: 16384, y: 16384 };
        let mut scrubber = CursorScrubber {
            shape: vec![0; (CURSOR_MASK * CURSOR_MASK) as usize],
            has_shape: true,
            ..Default::default()
        };
        scrubber.shape[(CURSOR_LEAD * CURSOR_MASK + CURSOR_LEAD) as usize] = 1;

        let mut base = self::frame(width, height, stride);
        base.data.fill(0x10);
        base.cursor = Some(p0);
        base.data[32 * stride + 32 * 4] = 0xee;
        scrubber.scrub(&mut base);
        assert_eq!(base.data[32 * stride + 32 * 4], 0x10);

        let mut changed = self::frame(width, height, stride);
        changed.data.fill(0x10);
        changed.cursor = Some(p0);
        changed.data[32 * stride + 32 * 4] = 0xee;
        changed.data[32 * stride + 34 * 4] = 0x80;
        changed.data[36 * stride + 32 * 4] = 0x70;
        scrubber.scrub(&mut changed);
        assert_eq!(changed.data[32 * stride + 32 * 4], 0x10);
        assert_eq!(changed.data[32 * stride + 34 * 4], 0x80);
        assert_eq!(changed.data[36 * stride + 32 * 4], 0x70);
    }

    #[test]
    fn parses_xcursor_cursor_shape() {
        let mut data = Vec::new();
        data.extend_from_slice(b"Xcur");
        for value in [16u32, 1, 1, 0xfffd0002, 24, 28] {
            data.extend_from_slice(&value.to_le_bytes());
        }
        for value in [36u32, 0xfffd0002, 24, 1, 2, 2, 0, 0, 0] {
            data.extend_from_slice(&value.to_le_bytes());
        }
        for pixel in [0xff00_0000u32, 0x0000_0000, 0, 0] {
            data.extend_from_slice(&pixel.to_le_bytes());
        }
        let mask = xcursor_shape(&data, 24).expect("shape");
        assert_eq!(
            mask[(CURSOR_LEAD * CURSOR_MASK + CURSOR_LEAD) as usize],
            1
        );
        assert_eq!(
            mask[(CURSOR_LEAD * CURSOR_MASK + CURSOR_LEAD + 1) as usize],
            0
        );
    }

    #[test]
    fn parses_pointer_and_keyframe_ipc() {
        let mut buf = Vec::new();
        let mut key = false;
        let mut pointer = None;
        let mut cursor_events = Vec::new();
        let mut msg = ipc::pointer_event(1000, 2000).to_vec();
        msg.extend_from_slice(&ipc::REQUEST_KEYFRAME);
        msg.extend_from_slice(&ipc::pointer_event(3000, 4000));
        buf.extend_from_slice(&msg[..5]);
        apply_ipc(&mut buf, &mut key, &mut pointer, &mut cursor_events);
        assert!(!key);
        assert_eq!(pointer, None);
        buf.extend_from_slice(&msg[5..]);
        apply_ipc(&mut buf, &mut key, &mut pointer, &mut cursor_events);
        assert!(key);
        assert_eq!(pointer, Some(PointerPos { x: 3000, y: 4000 }));
        assert_eq!(
            cursor_events,
            vec![
                PointerPos { x: 1000, y: 2000 },
                PointerPos { x: 3000, y: 4000 }
            ]
        );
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
