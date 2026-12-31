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
    #[cfg(test)]
    y: Vec<u8>,
    #[cfg(test)]
    u: Vec<u8>,
    #[cfg(test)]
    v: Vec<u8>,
}

impl FrameConverter {
    pub fn new(src_width: u32, src_height: u32, out_width: u32, out_height: u32) -> Self {
        #[cfg(test)]
        let y_len = out_width as usize * out_height as usize;
        #[cfg(test)]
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
            #[cfg(test)]
            y: vec![0u8; y_len],
            #[cfg(test)]
            u: vec![0u8; chroma_len],
            #[cfg(test)]
            v: vec![0u8; chroma_len],
        }
    }

    #[cfg(test)]
    pub fn convert<'a>(
        &'a mut self,
        bgra: &'a [u8],
        stride: usize,
        format: PixelFormat,
    ) -> Result<(&'a [u8], &'a [u8], &'a [u8]), String> {
        validate_source(self.src_width, self.src_height, stride, bgra.len())?;
        let out_width = self.out_width;
        let out_height = self.out_height;
        let (source, source_stride) = prepare_source(
            self.src_width,
            self.src_height,
            out_width,
            out_height,
            &mut self.scaled,
            bgra,
            stride,
        );
        let cw = out_width.div_ceil(2) as usize;
        convert_to_planes(
            source,
            source_stride,
            format,
            out_width,
            out_height,
            &mut self.y,
            out_width as usize,
            &mut self.u,
            cw,
            &mut self.v,
            cw,
        )?;
        Ok((self.y.as_slice(), self.u.as_slice(), self.v.as_slice()))
    }

    pub fn convert_into(
        &mut self,
        bgra: &[u8],
        stride: usize,
        format: PixelFormat,
        y: &mut [u8],
        y_stride: usize,
        u: &mut [u8],
        u_stride: usize,
        v: &mut [u8],
        v_stride: usize,
    ) -> Result<(), String> {
        validate_source(self.src_width, self.src_height, stride, bgra.len())?;
        let out_width = self.out_width;
        let out_height = self.out_height;
        let (source, source_stride) = prepare_source(
            self.src_width,
            self.src_height,
            out_width,
            out_height,
            &mut self.scaled,
            bgra,
            stride,
        );
        convert_to_planes(
            source,
            source_stride,
            format,
            out_width,
            out_height,
            y,
            y_stride,
            u,
            u_stride,
            v,
            v_stride,
        )
    }
}

fn validate_source(
    src_width: u32,
    src_height: u32,
    stride: usize,
    len: usize,
) -> Result<(), String> {
    let src_row = src_width as usize * 4;
    if stride < src_row {
        return Err("capture stride smaller than width".into());
    }
    let needed = stride
        .checked_mul(src_height as usize - 1)
        .and_then(|n| n.checked_add(src_row))
        .ok_or_else(|| "capture size overflow".to_string())?;
    if len < needed {
        return Err("capture buffer too small".into());
    }
    Ok(())
}

fn prepare_source<'a>(
    src_width: u32,
    src_height: u32,
    out_width: u32,
    out_height: u32,
    scaled: &'a mut Vec<u8>,
    bgra: &'a [u8],
    stride: usize,
) -> (&'a [u8], usize) {
    if scaled.is_empty() {
        return (bgra, stride);
    }
    let src_row = src_width as usize * 4;
    for y in 0..out_height as usize {
        let sy = y * src_height as usize / out_height as usize;
        let src_line = &bgra[sy * stride..sy * stride + src_row];
        let dst_line = &mut scaled[y * out_width as usize * 4..(y + 1) * out_width as usize * 4];
        for x in 0..out_width as usize {
            let sx = x * src_width as usize / out_width as usize;
            dst_line[x * 4..x * 4 + 4].copy_from_slice(&src_line[sx * 4..sx * 4 + 4]);
        }
    }
    (scaled.as_slice(), out_width as usize * 4)
}

fn convert_to_planes(
    source: &[u8],
    source_stride: usize,
    format: PixelFormat,
    out_width: u32,
    out_height: u32,
    y: &mut [u8],
    y_stride: usize,
    u: &mut [u8],
    u_stride: usize,
    v: &mut [u8],
    v_stride: usize,
) -> Result<(), String> {
    let mut planar = YuvPlanarImageMut {
        y_plane: yuv::BufferStoreMut::Borrowed(y),
        y_stride: y_stride as u32,
        u_plane: yuv::BufferStoreMut::Borrowed(u),
        u_stride: u_stride as u32,
        v_plane: yuv::BufferStoreMut::Borrowed(v),
        v_stride: v_stride as u32,
        width: out_width,
        height: out_height,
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
    result.map_err(|e| format!("rgb to yuv420: {e}"))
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
    fn converts_directly_into_strided_planes() {
        let mut conv = FrameConverter::new(4, 4, 4, 4);
        let pixels = vec![0x40u8; 4 * 4 * 4];
        let mut y = vec![0u8; 8 * 4];
        let mut u = vec![0u8; 4 * 2];
        let mut v = vec![0u8; 4 * 2];
        conv.convert_into(
            &pixels,
            16,
            PixelFormat::Bgra,
            &mut y,
            8,
            &mut u,
            4,
            &mut v,
            4,
        )
        .unwrap();
        let (ref_y, ref_u, ref_v) = conv.convert(&pixels, 16, PixelFormat::Bgra).unwrap();
        assert_eq!(&y[..4], &ref_y[..4]);
        assert_eq!(&u[..2], &ref_u[..2]);
        assert_eq!(&v[..2], &ref_v[..2]);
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
