use std::ffi::CString;
use std::os::fd::{AsFd, AsRawFd, FromRawFd, OwnedFd};
use std::ptr;

use wayland_client::protocol::{
    wl_buffer, wl_output, wl_registry, wl_shm, wl_shm_pool,
};
use wayland_client::{
    delegate_noop, Connection, Dispatch, EventQueue, QueueHandle, WEnum,
};
use wayland_protocols::wp::linux_dmabuf::zv1::client::{
    zwp_linux_buffer_params_v1::{self, ZwpLinuxBufferParamsV1},
    zwp_linux_dmabuf_v1::ZwpLinuxDmabufV1,
};
use wayland_protocols_wlr::screencopy::v1::client::{
    zwlr_screencopy_frame_v1::{self, ZwlrScreencopyFrameV1},
    zwlr_screencopy_manager_v1::ZwlrScreencopyManagerV1,
};

const DRM_FORMAT_XRGB8888: u32 = 0x34325258;
const DRM_IOCTL_BASE: u32 = b'd' as u32;

const fn drm_iowr<T>(nr: u8) -> libc::c_ulong {
    ((3 << 30)
        | ((std::mem::size_of::<T>() as u32) << 16)
        | (DRM_IOCTL_BASE << 8)
        | nr as u32) as libc::c_ulong
}

#[repr(C)]
struct DrmCreateDumb {
    height: u32,
    width: u32,
    bpp: u32,
    flags: u32,
    handle: u32,
    pitch: u32,
    size: u64,
}

#[repr(C)]
struct DrmMapDumb {
    handle: u32,
    pad: u32,
    offset: u64,
}

#[repr(C)]
struct DrmDestroyDumb {
    handle: u32,
}

#[repr(C)]
struct DmaBufExportSyncFile {
    flags: u32,
    fd: i32,
}

const DMA_BUF_IOCTL_EXPORT_SYNC_FILE: libc::c_ulong = ((3 << 30)
    | ((std::mem::size_of::<DmaBufExportSyncFile>() as u32) << 16)
    | ((b'b' as u32) << 8)
    | 2) as libc::c_ulong;
const DMA_BUF_SYNC_READ: u32 = 1;

#[repr(C)]
struct DrmPrimeHandle {
    handle: u32,
    flags: u32,
    fd: i32,
}

struct DmabufMap {
    drm_fd: OwnedFd,
    prime_fd: OwnedFd,
    handle: u32,
    ptr: *mut u8,
    len: usize,
    stride: u32,
    width: u32,
    height: u32,
}

impl Drop for DmabufMap {
    fn drop(&mut self) {
        if !self.ptr.is_null() {
            unsafe {
                libc::munmap(self.ptr as *mut libc::c_void, self.len);
            }
        }
        let mut arg = DrmDestroyDumb {
            handle: self.handle,
        };
        unsafe {
            libc::ioctl(
                self.drm_fd.as_raw_fd(),
                drm_iowr::<DrmDestroyDumb>(0xb4),
                &mut arg,
            );
        }
    }
}

struct DmabufSlot {
    map: DmabufMap,
    buffer: wl_buffer::WlBuffer,
}

fn create_dmabuf_slot(
    dmabuf: &ZwpLinuxDmabufV1,
    width: u32,
    height: u32,
    format: u32,
    qh: &QueueHandle<WaylandState>,
) -> Option<DmabufSlot> {
    let map = open_dmabuf(width, height)?;
    let params = dmabuf.create_params(qh, ());
    params.add(map.prime_fd.as_fd(), 0, 0, map.stride, 0, 0);
    let buffer = params.create_immed(
        width as i32,
        height as i32,
        format,
        zwp_linux_buffer_params_v1::Flags::empty(),
        qh,
        (),
    );
    params.destroy();
    Some(DmabufSlot { map, buffer })
}

fn export_dmabuf_sync(fd: libc::c_int) -> Result<OwnedFd, String> {
    let mut arg = DmaBufExportSyncFile {
        flags: DMA_BUF_SYNC_READ,
        fd: -1,
    };
    if unsafe {
        libc::ioctl(fd, DMA_BUF_IOCTL_EXPORT_SYNC_FILE, &mut arg)
    } != 0
        || arg.fd < 0
    {
        return Err(format!(
            "export dmabuf sync file: {}",
            std::io::Error::last_os_error()
        ));
    }
    Ok(unsafe { OwnedFd::from_raw_fd(arg.fd) })
}

fn wait_dmabuf_written(fd: libc::c_int) -> Result<(), String> {
    let sync = export_dmabuf_sync(fd)?;
    let mut pfd = libc::pollfd {
        fd: sync.as_raw_fd(),
        events: libc::POLLIN,
        revents: 0,
    };
    loop {
        let rc = unsafe { libc::poll(&mut pfd, 1, 1000) };
        if rc > 0 {
            if pfd.revents & (libc::POLLERR | libc::POLLNVAL) != 0 {
                return Err(format!("dmabuf sync error: revents={}", pfd.revents));
            }
            return Ok(());
        }
        if rc == 0 {
            return Err("timed out waiting for dmabuf frame".into());
        }
        let err = std::io::Error::last_os_error();
        if err.kind() != std::io::ErrorKind::Interrupted {
            return Err(format!("wait dmabuf sync: {err}"));
        }
    }
}

fn destroy_dumb(drm_fd: libc::c_int, handle: u32) {
    let mut arg = DrmDestroyDumb { handle };
    unsafe {
        libc::ioctl(
            drm_fd,
            drm_iowr::<DrmDestroyDumb>(0xb4),
            &mut arg,
        );
    }
}

fn open_dmabuf(width: u32, height: u32) -> Option<DmabufMap> {
    let mut paths: Vec<std::path::PathBuf> = Vec::new();
    if let Ok(entries) = std::fs::read_dir("/dev/dri") {
        let mut names: Vec<String> = entries
            .filter_map(|e| e.ok())
            .filter_map(|e| e.file_name().into_string().ok())
            .filter(|n| n.starts_with("card"))
            .collect();
        names.sort();
        for name in names {
            paths.push(std::path::Path::new("/dev/dri").join(name));
        }
    }
    for path in paths {
        let fd = unsafe {
            libc::open(
                CString::new(path.to_str()?).ok()?.as_ptr(),
                libc::O_RDWR | libc::O_CLOEXEC,
            )
        };
        if fd < 0 {
            continue;
        }
        let drm_fd = unsafe { OwnedFd::from_raw_fd(fd) };
        let mut create = DrmCreateDumb {
            height,
            width,
            bpp: 32,
            flags: 0,
            handle: 0,
            pitch: 0,
            size: 0,
        };
        if unsafe {
            libc::ioctl(
                drm_fd.as_raw_fd(),
                drm_iowr::<DrmCreateDumb>(0xb2),
                &mut create,
            )
        } != 0
        {
            continue;
        }
        let mut map_arg = DrmMapDumb {
            handle: create.handle,
            pad: 0,
            offset: 0,
        };
        if unsafe {
            libc::ioctl(
                drm_fd.as_raw_fd(),
                drm_iowr::<DrmMapDumb>(0xb3),
                &mut map_arg,
            )
        } != 0
        {
            destroy_dumb(drm_fd.as_raw_fd(), create.handle);
            continue;
        }
        let mut prime = DrmPrimeHandle {
            handle: create.handle,
            flags: (libc::O_RDWR | libc::O_CLOEXEC) as u32,
            fd: -1,
        };
        if unsafe {
            libc::ioctl(
                drm_fd.as_raw_fd(),
                drm_iowr::<DrmPrimeHandle>(0x2d),
                &mut prime,
            )
        } != 0
            || prime.fd < 0
        {
            destroy_dumb(drm_fd.as_raw_fd(), create.handle);
            continue;
        }
        let prime_fd = unsafe { OwnedFd::from_raw_fd(prime.fd) };
        // Without sync_file we cannot tell when the compositor GPU finished writing.
        if export_dmabuf_sync(prime_fd.as_raw_fd()).is_err() {
            destroy_dumb(drm_fd.as_raw_fd(), create.handle);
            continue;
        }
        let mapped = unsafe {
            libc::mmap(
                ptr::null_mut(),
                create.size as usize,
                libc::PROT_READ | libc::PROT_WRITE,
                libc::MAP_SHARED,
                drm_fd.as_raw_fd(),
                map_arg.offset as libc::off_t,
            )
        };
        if mapped == libc::MAP_FAILED {
            destroy_dumb(drm_fd.as_raw_fd(), create.handle);
            continue;
        }
        return Some(DmabufMap {
            drm_fd,
            prime_fd,
            handle: create.handle,
            ptr: mapped as *mut u8,
            len: create.size as usize,
            stride: create.pitch,
            width,
            height,
        });
    }
    None
}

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

#[derive(Clone, Copy)]
struct FrameMeta {
    width: u32,
    height: u32,
    stride: usize,
    y_invert: bool,
    format: PixelFormat,
    dmabuf: bool,
    slot: usize,
}

struct WaylandState {
    shm: Option<wl_shm::WlShm>,
    output: Option<wl_output::WlOutput>,
    manager: Option<ZwlrScreencopyManagerV1>,
    map: Option<ShmMap>,
    format: Option<wl_shm::Format>,
    shm_format: Option<wl_shm::Format>,
    dmabuf: Option<ZwpLinuxDmabufV1>,
    dmabuf_format: Option<u32>,
    dmabuf_slots: [Option<DmabufSlot>; 2],
    dmabuf_slot: usize,
    dmabuf_active: bool,
    copy_sent: bool,
    manager_v3: bool,
    width: u32,
    height: u32,
    stride: u32,
    y_invert: bool,
    ready: bool,
    failed: Option<String>,
    pending: Option<PendingFrame>,
    delayed: Option<FrameMeta>,
}

impl Default for WaylandState {
    fn default() -> Self {
        Self {
            shm: None,
            output: None,
            manager: None,
            map: None,
            format: None,
            shm_format: None,
            dmabuf: None,
            dmabuf_format: None,
            dmabuf_slots: [None, None],
            dmabuf_slot: 1,
            dmabuf_active: false,
            copy_sent: false,
            manager_v3: false,
            width: 0,
            height: 0,
            stride: 0,
            y_invert: false,
            ready: false,
            failed: None,
            pending: None,
            delayed: None,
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
                    state.manager_v3 = version >= 3;
                    state.manager = Some(registry.bind::<ZwlrScreencopyManagerV1, _, _>(
                        name,
                        version.min(3),
                        qh,
                        (),
                    ));
                }
                "zwp_linux_dmabuf_v1" if state.dmabuf.is_none() => {
                    state.dmabuf = Some(registry.bind::<ZwpLinuxDmabufV1, _, _>(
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
                state.shm_format = Some(format);
                state.dmabuf_format = None;
                state.width = width;
                state.height = height;
                state.stride = stride;
                if !state.manager_v3 && !state.copy_sent {
                    if let Err(err) = start_copy(state, frame, qh) {
                        state.failed = Some(err);
                    }
                }
            }
            zwlr_screencopy_frame_v1::Event::LinuxDmabuf { format, .. } => {
                state.dmabuf_format = Some(format);
            }
            zwlr_screencopy_frame_v1::Event::BufferDone => {
                if !state.copy_sent {
                    if let Err(err) = start_copy(state, frame, qh) {
                        state.failed = Some(err);
                    }
                }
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
delegate_noop!(WaylandState: ignore ZwpLinuxDmabufV1);
delegate_noop!(WaylandState: ignore ZwpLinuxBufferParamsV1);

fn start_copy(
    state: &mut WaylandState,
    frame: &ZwlrScreencopyFrameV1,
    qh: &QueueHandle<WaylandState>,
) -> Result<(), String> {
    let width = state.width;
    let height = state.height;
    let stride = state.stride;
    if width == 0 || height == 0 {
        return Err("invalid Wayland frame dimensions".into());
    }
    if let (Some(dmabuf), Some(format)) = (state.dmabuf.clone(), state.dmabuf_format) {
        if format == DRM_FORMAT_XRGB8888 {
            let needs_new = state.dmabuf_slots.iter().any(|slot| {
                slot.as_ref()
                    .is_none_or(|s| s.map.width != width || s.map.height != height)
            });
            if needs_new {
                for slot in state.dmabuf_slots.iter_mut() {
                    if let Some(old) = slot.take() {
                        old.buffer.destroy();
                    }
                }
                let first = create_dmabuf_slot(&dmabuf, width, height, format, qh);
                if let Some(first) = first {
                    if let Some(second) = create_dmabuf_slot(&dmabuf, width, height, format, qh) {
                        state.dmabuf_slots[0] = Some(first);
                        state.dmabuf_slots[1] = Some(second);
                        state.dmabuf_slot = 1;
                    } else {
                        first.buffer.destroy();
                    }
                }
            }
            if state.dmabuf_slots.iter().all(|slot| slot.is_some()) {
                if state.pending.is_none() {
                    return Err("screencopy frame missing".into());
                }
                let target = 1 - state.dmabuf_slot;
                let stride;
                {
                    let slot = state.dmabuf_slots[target].as_ref().unwrap();
                    frame.copy(&slot.buffer);
                    stride = slot.map.stride;
                }
                state.dmabuf_slot = target;
                state.format = Some(wl_shm::Format::Xrgb8888);
                state.stride = stride;
                state.dmabuf_active = true;
                state.copy_sent = true;
                return Ok(());
            }
            state.dmabuf = None;
        }
    }
    let format = state
        .shm_format
        .ok_or_else(|| "unsupported wl_shm format".to_string())?;
    let size = stride as usize * height as usize;
    state.ensure_map(size)?;
    let shm = state
        .shm
        .as_ref()
        .ok_or_else(|| "wl_shm missing".to_string())?;
    let map = state
        .map
        .as_ref()
        .ok_or_else(|| "frame map missing".to_string())?;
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
        return Err("screencopy frame missing".into());
    };
    if let Some(old) = pending.buffer.replace(buffer) {
        old.destroy();
    }
    frame.copy(pending.buffer.as_ref().unwrap());
    state.format = Some(format);
    state.dmabuf_active = false;
    state.copy_sent = true;
    Ok(())
}

fn start_frame(
    queue: &mut EventQueue<WaylandState>,
    state: &mut WaylandState,
) -> Result<(), String> {
    state.ready = false;
    state.failed = None;
    state.y_invert = false;
    state.copy_sent = false;
    let qh = queue.handle();
    let manager = state
        .manager
        .as_ref()
        .ok_or_else(|| "screencopy manager missing".to_string())?;
    let output = state
        .output
        .as_ref()
        .ok_or_else(|| "Wayland output missing".to_string())?;
    // The browser draws the cursor locally; excluding it keeps pointer-only
    // movement from producing changed frames and triggering a full encode.
    let frame = manager.capture_output(0, output, &qh, ());
    state.pending = Some(PendingFrame {
        frame,
        buffer: None,
    });
    queue
        .flush()
        .map_err(|e| format!("Wayland flush: {e}"))?;
    // BufferDone arrives immediately; submit copy before returning so the
    // compositor can capture the very next commit.
    while !state.copy_sent && state.failed.is_none() {
        queue
            .dispatch_pending(state)
            .map_err(|e| format!("Wayland dispatch: {e}"))?;
        if !state.copy_sent && state.failed.is_none() {
            queue
                .blocking_dispatch(state)
                .map_err(|e| format!("Wayland dispatch: {e}"))?;
        }
    }
    if let Some(err) = state.failed.take() {
        return Err(err);
    }
    Ok(())
}

fn wait_ready(queue: &mut EventQueue<WaylandState>, state: &mut WaylandState) -> Result<(), String> {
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
    Ok(())
}

fn snapshot_frame(state: &WaylandState) -> FrameMeta {
    FrameMeta {
        width: state.width,
        height: state.height,
        stride: state.stride as usize,
        y_invert: state.y_invert,
        format: match state.format {
            Some(wl_shm::Format::Xbgr8888 | wl_shm::Format::Abgr8888) => PixelFormat::Rgba,
            _ => PixelFormat::Bgra,
        },
        dmabuf: state.dmabuf_active,
        slot: state.dmabuf_slot,
    }
}

fn destroy_pending(state: &mut WaylandState) {
    if let Some(pending) = state.pending.take() {
        if let Some(buffer) = pending.buffer {
            buffer.destroy();
        }
        pending.frame.destroy();
    }
}

fn copy_frame(
    state: &WaylandState,
    meta: FrameMeta,
    out: &mut Vec<u8>,
) -> Result<FrameInfo, String> {
    let width = meta.width;
    let height = meta.height;
    let stride = meta.stride;
    let row_bytes = width as usize * 4;
    let (ptr, len) = if meta.dmabuf {
        let slot_ref = state.dmabuf_slots[meta.slot]
            .as_ref()
            .ok_or_else(|| "Wayland dmabuf buffer missing".to_string())?;
        wait_dmabuf_written(slot_ref.map.prime_fd.as_raw_fd())?;
        (slot_ref.map.ptr as *const u8, slot_ref.map.len)
    } else {
        let map = state
            .map
            .as_ref()
            .ok_or_else(|| "Wayland frame buffer missing".to_string())?;
        (map.ptr as *const u8, map.len)
    };
    if width == 0 || height == 0 || stride < row_bytes || len < stride * height as usize {
        return Err("invalid Wayland frame dimensions".into());
    }
    out.clear();
    out.reserve(stride * height as usize);
    let pixels = unsafe { std::slice::from_raw_parts(ptr, stride * height as usize) };
    if meta.y_invert {
        for row in (0..height as usize).rev() {
            out.extend_from_slice(&pixels[row * stride..(row + 1) * stride]);
        }
    } else {
        out.extend_from_slice(pixels);
    }
    Ok(FrameInfo {
        width,
        height,
        stride,
        format: meta.format,
    })
}

fn finish_frame(
    queue: &mut EventQueue<WaylandState>,
    state: &mut WaylandState,
    out: &mut Vec<u8>,
) -> Result<FrameInfo, String> {
    wait_ready(queue, state)?;
    let meta = snapshot_frame(state);
    destroy_pending(state);
    if !meta.dmabuf {
        let info = copy_frame(state, meta, out)?;
        start_frame(queue, state)?;
        return Ok(info);
    }
    if let Some(delayed) = state.delayed.take() {
        // The delayed slot was copied by an earlier commit; its GPU write is done by now.
        let info = copy_frame(state, delayed, out)?;
        start_frame(queue, state)?;
        state.delayed = Some(meta);
        return Ok(info);
    }
    // Warm up: queue frame 2, wait for its commit so frame 1's GPU write is complete.
    start_frame(queue, state)?;
    wait_ready(queue, state)?;
    let meta2 = snapshot_frame(state);
    destroy_pending(state);
    let info = copy_frame(state, meta, out)?;
    start_frame(queue, state)?;
    state.delayed = Some(meta2);
    Ok(info)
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

        start_frame(&mut queue, &mut state)?;
        let mut first = Vec::new();
        let info = finish_frame(&mut queue, &mut state, &mut first)?;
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
        finish_frame(&mut self.queue, &mut self.state, out)
    }
}
