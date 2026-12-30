pub mod wayland;
pub mod x11;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum PixelFormat {
    Bgra,
    Rgba,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct FrameInfo {
    pub width: u32,
    pub height: u32,
    pub stride: usize,
    pub format: PixelFormat,
}

pub trait Capture {
    fn dimensions(&self) -> (u32, u32);
    fn capture(&mut self, out: &mut Vec<u8>) -> Result<FrameInfo, String>;
}
