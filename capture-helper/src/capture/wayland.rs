use std::ffi::CString;
use std::os::fd::{AsFd, AsRawFd, FromRawFd, OwnedFd};
use std::ptr;

use wayland_client::protocol::{
    wl_buffer, wl_output, wl_registry, wl_shm, wl_shm_pool,
};
use wayland_client::{
    delegate_noop, Connection, Dispatch, EventQueue, QueueHandle, WEnum,
};
use wayland_protocols_wlr::screencopy::v1::client::{
    zwlr_screencopy_frame_v1::{self, ZwlrScreencopyFrameV1},
    zwlr_screencopy_manager_v1::ZwlrScreencopyManagerV1,
};

use super::{Capture, FrameInfo, PixelFormat};

struct ShmMap {
    fd: OwnedFd,
    ptr: *mut u8,
    len: usize,
}

impl Drop for ShmMap {
    fn drop(&mut self) {
        if !self.ptr.is_null() {
            unsafe {
                libc::munmap(self.ptr as *mut libc::c_void, self.len);
            }
        }
    }
}

struct PendingFrame {
    frame: ZwlrScreencopyFrameV1,
    buffer: Option<wl_buffer::WlBuffer>,
}

struct WaylandState {
    shm: Option<wl_shm::WlShm>,
    output: Option<wl_output::WlOutput>,
    manager: Option<ZwlrScreencopyManagerV1>,
    map: Option<ShmMap>,
    format: Option<wl_shm::Format>,
    width: u32,
    height: u32,
    stride: u32,
    y_invert: bool,
    ready: bool,
    failed: Option<String>,
    pending: Option<PendingFrame>,
}

impl Default for WaylandState {
    fn default() -> Self {
        Self {
            shm: None,
            output: None,
            manager: None,
            map: None,
            format: None,
            width: 0,
            height: 0,
            stride: 0,
            y_invert: false,
            ready: false,
            failed: None,
            pending: None,
        }
    }
}

impl WaylandState {
    fn ensure_map(&mut self, size: usize) -> Result<(), String> {
        if self.map.as_ref().is_some_and(|m| m.len == size) {
            return Ok(());
        }
        self.map = None;

        let name = CString::new("server-bridge-capture").unwrap();
        let fd = unsafe { libc::memfd_create(name.as_ptr(), libc::MFD_CLOEXEC) };
        if fd < 0 {
            return Err(format!("memfd_create failed: {}", std::io::Error::last_os_error()));
        }
        let owned = unsafe { OwnedFd::from_raw_fd(fd) };
        if unsafe { libc::ftruncate(owned.as_raw_fd(), size as libc::off_t) } != 0 {
            return Err(format!("ftruncate failed: {}", std::io::Error::last_os_error()));
        }
        let mapped = unsafe {
            libc::mmap(
                ptr::null_mut(),
                size,
                libc::PROT_READ | libc::PROT_WRITE,
                libc::MAP_SHARED,
                owned.as_raw_fd(),
                0,
            )
        };
        if mapped == libc::MAP_FAILED {
            return Err(format!("mmap failed: {}", std::io::Error::last_os_error()));
        }
        self.map = Some(ShmMap {
            fd: owned,
            ptr: mapped as *mut u8,
            len: size,
        });
        Ok(())
    }
}

impl Dispatch<wl_registry::WlRegistry, ()> for WaylandState {
    fn event(
        state: &mut Self,
        registry: &wl_registry::WlRegistry,
        event: wl_registry::Event,
        _: &(),
        _: &Connection,
        qh: &QueueHandle<Self>,
    ) {
        if let wl_registry::Event::Global {
            name,
            interface,
            version,
        } = event
        {
            match interface.as_str() {
                "wl_shm" if state.shm.is_none() => {
                    state.shm = Some(registry.bind::<wl_shm::WlShm, _, _>(
                        name,
                        version.min(1),
                        qh,
                        (),
                    ));
                }
                "wl_output" if state.output.is_none() => {
                    state.output = Some(registry.bind::<wl_output::WlOutput, _, _>(
                        name,
                        version.min(4),
                        qh,
                        (),
                    ));
                }
                "zwlr_screencopy_manager_v1" if state.manager.is_none() => {
                    state.manager = Some(registry.bind::<ZwlrScreencopyManagerV1, _, _>(
                        name,
                        version.min(3),
                        qh,
                        (),
                    ));
                }
                _ => {}
            }
        }
    }
}

impl Dispatch<ZwlrScreencopyFrameV1, ()> for WaylandState {
    fn event(
        state: &mut Self,
        frame: &ZwlrScreencopyFrameV1,
        event: zwlr_screencopy_frame_v1::Event,
        _: &(),
        _: &Connection,
        qh: &QueueHandle<Self>,
    ) {
        match event {
            zwlr_screencopy_frame_v1::Event::Buffer {
                format,
                width,
                height,
                stride,
            } => {
                let format = match format {
                    WEnum::Value(format) => format,
                    WEnum::Unknown(raw) => {
                        state.failed = Some(format!("unsupported wl_shm format {raw}"));
                        return;
                    }
                };
                if !matches!(
                    format,
                    wl_shm::Format::Xrgb8888
                        | wl_shm::Format::Argb8888
                        | wl_shm::Format::Xbgr8888
                        | wl_shm::Format::Abgr8888
                ) {
                    state.failed = Some(format!("unsupported wl_shm format {format:?}"));
                    return;
                }
                let size = stride as usize * height as usize;
                if let Err(err) = state.ensure_map(size) {
                    state.failed = Some(err);
                    return;
                }
                let Some(shm) = state.shm.as_ref() else {
                    state.failed = Some("wl_shm missing".into());
                    return;
                };
                let Some(map) = state.map.as_ref() else {
                    state.failed = Some("frame map missing".into());
                    return;
                };
                let pool = shm.create_pool(map.fd.as_fd(), size as i32, qh, ());
                let buffer = pool.create_buffer(
                    0,
                    width as i32,
                    height as i32,
                    stride as i32,
                    format,
                    qh,
                    (),
                );
                pool.destroy();
                let Some(pending) = state.pending.as_mut() else {
                    buffer.destroy();
                    state.failed = Some("screencopy frame missing".into());
                    return;
                };
                if let Some(old) = pending.buffer.replace(buffer) {
                    old.destroy();
                }
                frame.copy(pending.buffer.as_ref().unwrap());
                state.format = Some(format);
                state.width = width;
                state.height = height;
                state.stride = stride;
            }
            zwlr_screencopy_frame_v1::Event::Flags { flags } => {
                if let WEnum::Value(flags) = flags {
                    state.y_invert = flags
                        .contains(zwlr_screencopy_frame_v1::Flags::YInvert);
                }
            }
            zwlr_screencopy_frame_v1::Event::Ready { .. } => {
                state.ready = true;
            }
            zwlr_screencopy_frame_v1::Event::Failed => {
                state.failed = Some("compositor failed to copy frame".into());
            }
            _ => {}
        }
    }
}

delegate_noop!(WaylandState: ignore wl_shm::WlShm);
delegate_noop!(WaylandState: ignore wl_shm_pool::WlShmPool);
impl Dispatch<wl_buffer::WlBuffer, ()> for WaylandState {
    fn event(
        _: &mut Self,
        _: &wl_buffer::WlBuffer,
        _: wl_buffer::Event,
        _: &(),
        _: &Connection,
        _: &QueueHandle<Self>,
    ) {
    }
}
delegate_noop!(WaylandState: ignore wl_output::WlOutput);
delegate_noop!(WaylandState: ignore ZwlrScreencopyManagerV1);

fn start_frame(
    queue: &EventQueue<WaylandState>,
    state: &mut WaylandState,
) -> Result<(), String> {
    state.ready = false;
    state.failed = None;
    state.y_invert = false;
    let qh = queue.handle();
    let manager = state
        .manager
        .as_ref()
        .ok_or_else(|| "screencopy manager missing".to_string())?;
    let output = state
        .output
        .as_ref()
        .ok_or_else(|| "Wayland output missing".to_string())?;
    let frame = manager.capture_output(1, output, &qh, ());
    state.pending = Some(PendingFrame {
        frame,
        buffer: None,
    });
    // Send capture request now so the compositor works while encoder runs.
    queue
        .flush()
        .map_err(|e| format!("Wayland flush: {e}"))?;
    Ok(())
}

fn finish_frame(
    queue: &mut EventQueue<WaylandState>,
    state: &mut WaylandState,
    out: &mut Vec<u8>,
) -> Result<FrameInfo, String> {
    while !state.ready && state.failed.is_none() {
        queue
            .dispatch_pending(state)
            .map_err(|e| format!("Wayland dispatch: {e}"))?;
        if !state.ready && state.failed.is_none() {
            queue
                .blocking_dispatch(state)
                .map_err(|e| format!("Wayland dispatch: {e}"))?;
        }
    }
    if let Some(err) = state.failed.take() {
        if let Some(pending) = state.pending.take() {
            if let Some(buffer) = pending.buffer {
                buffer.destroy();
            }
            pending.frame.destroy();
        }
        return Err(err);
    }
    let map = state
        .map
        .as_ref()
        .ok_or_else(|| "Wayland frame buffer missing".to_string())?;
    let width = state.width;
    let height = state.height;
    let stride = state.stride as usize;
    let row_bytes = width as usize * 4;
    if width == 0 || height == 0 || stride < row_bytes || map.len < stride * height as usize {
        return Err("invalid Wayland frame dimensions".into());
    }
    out.clear();
    out.reserve(stride * height as usize);
    let pixels =
        unsafe { std::slice::from_raw_parts(map.ptr, stride * height as usize) };
    if state.y_invert {
        for row in (0..height as usize).rev() {
            out.extend_from_slice(&pixels[row * stride..(row + 1) * stride]);
        }
    } else {
        out.extend_from_slice(pixels);
    }
    let format = match state.format {
        Some(wl_shm::Format::Xbgr8888 | wl_shm::Format::Abgr8888) => PixelFormat::Rgba,
        _ => PixelFormat::Bgra,
    };
    if let Some(pending) = state.pending.take() {
        if let Some(buffer) = pending.buffer {
            buffer.destroy();
        }
        pending.frame.destroy();
    }
    Ok(FrameInfo {
        width,
        height,
        stride,
        format,
    })
}

pub struct WaylandCapture {
    _conn: Connection,
    queue: EventQueue<WaylandState>,
    state: WaylandState,
    pending: Option<Vec<u8>>,
    info: FrameInfo,
}

impl WaylandCapture {
    pub fn new() -> Result<Self, String> {
        let conn = Connection::connect_to_env()
            .map_err(|e| format!("connect Wayland: {e}"))?;
        let mut queue = conn.new_event_queue();
        let qh = queue.handle();
        conn.display().get_registry(&qh, ());
        let mut state = WaylandState::default();
        queue
            .roundtrip(&mut state)
            .map_err(|e| format!("Wayland registry roundtrip: {e}"))?;

        if state.shm.is_none() {
            return Err("Wayland compositor has no wl_shm".into());
        }
        if state.output.is_none() {
            return Err("Wayland compositor has no wl_output".into());
        }
        if state.manager.is_none() {
            return Err("Wayland compositor has no zwlr_screencopy_manager_v1".into());
        }

        start_frame(&queue, &mut state)?;
        let mut first = Vec::new();
        let info = finish_frame(&mut queue, &mut state, &mut first)?;
        // Kick the next copy immediately; encode overlaps with compositor paint.
        start_frame(&queue, &mut state)?;
        Ok(Self {
            _conn: conn,
            queue,
            state,
            pending: Some(first),
            info,
        })
    }
}

impl Capture for WaylandCapture {
    fn dimensions(&self) -> (u32, u32) {
        (self.info.width, self.info.height)
    }

    fn capture(&mut self, out: &mut Vec<u8>) -> Result<FrameInfo, String> {
        if let Some(first) = self.pending.take() {
            *out = first;
            return Ok(self.info);
        }
        let info = finish_frame(&mut self.queue, &mut self.state, out)?;
        start_frame(&self.queue, &mut self.state)?;
        Ok(info)
    }
}
