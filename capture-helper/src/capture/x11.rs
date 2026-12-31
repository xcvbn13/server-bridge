use std::os::fd::{AsRawFd, OwnedFd};
use std::ptr;

use x11rb::connection::{Connection, RequestConnection};
use x11rb::protocol::shm::{self, ConnectionExt as _};
use x11rb::protocol::xproto::{self, ImageFormat};
use x11rb::rust_connection::RustConnection;

use super::{Capture, FrameInfo};

struct ShmMapping {
    ptr: *mut u8,
    len: usize,
}

impl Drop for ShmMapping {
    fn drop(&mut self) {
        if !self.ptr.is_null() {
            unsafe {
                libc::munmap(self.ptr as *mut libc::c_void, self.len);
            }
        }
    }
}

pub struct X11Capture {
    conn: RustConnection,
    root: xproto::Window,
    width: u16,
    height: u16,
    stride: usize,
    seg: shm::Seg,
    _fd: OwnedFd,
    mapping: ShmMapping,
}

impl X11Capture {
    pub fn new() -> Result<Self, String> {
        let (conn, screen_num) = x11rb::connect(None)
            .map_err(|e| format!("connect X11: {e}"))?;
        let screen = conn
            .setup()
            .roots
            .get(screen_num)
            .ok_or_else(|| "X11 screen missing".to_string())?
            .clone();
        if screen.root_depth != 24 && screen.root_depth != 32 {
            return Err(format!(
                "unsupported X11 root depth {} (need 24 or 32)",
                screen.root_depth
            ));
        }
        if conn.setup().image_byte_order != xproto::ImageOrder::LSB_FIRST {
            return Err("unsupported X11 byte order (need little-endian)".into());
        }
        let format = conn
            .setup()
            .pixmap_formats
            .iter()
            .find(|f| f.depth == screen.root_depth)
            .ok_or_else(|| "X11 root pixmap format missing".to_string())?;
        if format.bits_per_pixel != 32 {
            return Err(format!(
                "unsupported X11 bits_per_pixel {}",
                format.bits_per_pixel
            ));
        }

        if conn
            .extension_information(shm::X11_EXTENSION_NAME)
            .map_err(|e| format!("X11 shm query: {e}"))?
            .is_none()
        {
            return Err("X11 MIT-SHM extension unavailable".into());
        }
        let version = conn
            .shm_query_version()
            .map_err(|e| format!("X11 shm version request: {e}"))?
            .reply()
            .map_err(|e| format!("X11 shm version reply: {e}"))?;
        if version.major_version < 1
            || (version.major_version == 1 && version.minor_version < 2)
        {
            return Err(format!(
                "X11 MIT-SHM {}.{} lacks fd passing",
                version.major_version, version.minor_version
            ));
        }

        let width = screen.width_in_pixels;
        let height = screen.height_in_pixels;
        let stride = width as usize * 4;
        let len = stride * height as usize;
        let seg = conn
            .generate_id()
            .map_err(|e| format!("X11 shm id: {e}"))?;
        let reply = conn
            .shm_create_segment(seg, len as u32, false)
            .map_err(|e| format!("X11 shm create: {e}"))?
            .reply()
            .map_err(|e| format!("X11 shm create reply: {e}"))?;
        let fd = reply.shm_fd;
        let mapped = unsafe {
            libc::mmap(
                ptr::null_mut(),
                len,
                libc::PROT_READ | libc::PROT_WRITE,
                libc::MAP_SHARED,
                fd.as_raw_fd(),
                0,
            )
        };
        if mapped == libc::MAP_FAILED {
            let _ = conn.shm_detach(seg);
            return Err(format!(
                "X11 shm mmap failed: {}",
                std::io::Error::last_os_error()
            ));
        }

        Ok(Self {
            conn,
            root: screen.root,
            width,
            height,
            stride,
            seg,
            _fd: fd,
            mapping: ShmMapping {
                ptr: mapped as *mut u8,
                len,
            },
        })
    }
}

impl Capture for X11Capture {
    fn dimensions(&self) -> (u32, u32) {
        (self.width as u32, self.height as u32)
    }

    fn capture(&mut self, out: &mut Vec<u8>) -> Result<FrameInfo, String> {
        self.conn
            .shm_get_image(
                self.root,
                0,
                0,
                self.width,
                self.height,
                !0,
                u8::from(ImageFormat::Z_PIXMAP),
                self.seg,
                0,
            )
            .map_err(|e| format!("X11 shm get_image: {e}"))?
            .reply()
            .map_err(|e| format!("X11 shm get_image reply: {e}"))?;

        out.clear();
        out.reserve(self.mapping.len);
        let pixels =
            unsafe { std::slice::from_raw_parts(self.mapping.ptr, self.mapping.len) };
        out.extend_from_slice(pixels);

        Ok(FrameInfo {
            width: self.width as u32,
            height: self.height as u32,
            stride: self.stride,
            format: super::PixelFormat::Bgra,
        })
    }
}

impl Drop for X11Capture {
    fn drop(&mut self) {
        let _ = self.conn.shm_detach(self.seg);
    }
}
