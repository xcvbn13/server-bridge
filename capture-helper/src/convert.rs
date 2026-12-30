use yuv::{
    bgra_to_yuv420, rgba_to_yuv420, YuvConversionMode, YuvPlanarImageMut, YuvRange,
    YuvStandardMatrix,
};

use crate::capture::PixelFormat;

const YUV_MATRIX: YuvStandardMatrix = YuvStandardMatrix::Bt709;
const YUV_RANGE: YuvRange = YuvRange::Limited;
const YUV_MODE: YuvConversionMode = YuvConversionMode::Balanced;

pub struct FrameConverter {
    src_width: u32,
    src_height: u32,
    out_width: u32,
    out_height: u32,
    scaled: Vec<u8>,
    y: Vec<u8>,
    u: Vec<u8>,
    v: Vec<u8>,
}

impl FrameConverter {
    pub fn new(src_width: u32, src_height: u32, out_width: u32, out_height: u32) -> Self {
        let y_len = out_width as usize * out_height as usize;
        let chroma_len = (out_width as usize).div_ceil(2) * (out_height as usize).div_ceil(2);
        Self {
            src_width,
            src_height,
            out_width,
            out_height,
            scaled: if out_width != src_width || out_height != src_height {
                vec![0u8; out_width as usize * out_height as usize * 4]
            } else {
                Vec::new()
            },
            y: vec![0u8; y_len],
            u: vec![0u8; chroma_len],
            v: vec![0u8; chroma_len],
        }
    }

    pub fn convert<'a>(
        &'a mut self,
        bgra: &'a [u8],
        stride: usize,
        format: PixelFormat,
    ) -> Result<(&'a [u8], &'a [u8], &'a [u8]), String> {
        let src_row = self.src_width as usize * 4;
        if stride < src_row {
            return Err("capture stride smaller than width".into());
        }
        let needed = stride
            .checked_mul(self.src_height as usize - 1)
            .and_then(|n| n.checked_add(src_row))
            .ok_or_else(|| "capture size overflow".to_string())?;
        if bgra.len() < needed {
            return Err("capture buffer too small".into());
        }

        let (source, source_stride) = if self.scaled.is_empty() {
            (bgra, stride)
        } else {
            for y in 0..self.out_height as usize {
                let sy = y * self.src_height as usize / self.out_height as usize;
                let src_line = &bgra[sy * stride..sy * stride + src_row];
                let dst_line = &mut self.scaled
                    [y * self.out_width as usize * 4..(y + 1) * self.out_width as usize * 4];
                for x in 0..self.out_width as usize {
                    let sx = x * self.src_width as usize / self.out_width as usize;
                    dst_line[x * 4..x * 4 + 4].copy_from_slice(&src_line[sx * 4..sx * 4 + 4]);
                }
            }
            (
                self.scaled.as_slice(),
                self.out_width as usize * 4,
            )
        };

        let mut planar = YuvPlanarImageMut {
            y_plane: yuv::BufferStoreMut::Borrowed(&mut self.y),
            y_stride: self.out_width,
            u_plane: yuv::BufferStoreMut::Borrowed(&mut self.u),
            u_stride: self.out_width.div_ceil(2),
            v_plane: yuv::BufferStoreMut::Borrowed(&mut self.v),
            v_stride: self.out_width.div_ceil(2),
            width: self.out_width,
            height: self.out_height,
        };
        let result = match format {
            PixelFormat::Bgra => bgra_to_yuv420(
                &mut planar,
                source,
                source_stride as u32,
                YUV_RANGE,
                YUV_MATRIX,
                YUV_MODE,
            ),
            PixelFormat::Rgba => rgba_to_yuv420(
                &mut planar,
                source,
                source_stride as u32,
                YUV_RANGE,
                YUV_MATRIX,
                YUV_MODE,
            ),
        };
        result.map_err(|e| format!("rgb to yuv420: {e}"))?;
        Ok((self.y.as_slice(), self.u.as_slice(), self.v.as_slice()))
    }
}

pub fn output_size(width: u32, height: u32, scale: u32) -> (u32, u32) {
    let even = |v: u32| (v & !1).max(2);
    if scale >= 100 {
        return (even(width), even(height));
    }
    let scaled_width = even(width.saturating_mul(scale) / 100);
    let scaled_height = even((height as u64 * scaled_width as u64 / width.max(1) as u64) as u32);
    (scaled_width.min(even(width)), scaled_height.min(even(height)))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn computes_even_output_sizes() {
        assert_eq!(output_size(1920, 1080, 100), (1920, 1080));
        assert_eq!(output_size(1920, 1080, 50), (960, 540));
        assert_eq!(output_size(1919, 1079, 100), (1918, 1078));
        assert_eq!(output_size(1366, 768, 75), (1024, 574));
    }

    #[test]
    fn converts_bgra_to_i420() {
        let mut conv = FrameConverter::new(4, 4, 4, 4);
        let pixels = vec![0x40u8; 4 * 4 * 4];
        let (y, u, v) = conv.convert(&pixels, 16, PixelFormat::Bgra).unwrap();
        assert_eq!(y.len(), 16);
        assert_eq!(u.len(), 4);
        assert_eq!(v.len(), 4);
    }

    #[test]
    fn respects_rgba_channel_order() {
        let mut conv = FrameConverter::new(4, 4, 4, 4);
        let pixels = vec![0xff, 0, 0, 0].repeat(4 * 4);
        let (_, bgra_u, bgra_v) = conv.convert(&pixels, 16, PixelFormat::Bgra).unwrap();
        let bgra_chroma = (bgra_u[0], bgra_v[0]);
        let (_, rgba_u, rgba_v) = conv.convert(&pixels, 16, PixelFormat::Rgba).unwrap();
        assert_ne!((rgba_u[0], rgba_v[0]), bgra_chroma);
    }
}
