use std::ffi::CString;
use std::ptr;

use x264_sys::*;

pub struct EncoderConfig {
    pub fps: u32,
    pub bitrate_kbps: u32,
    pub crf: i32,
    pub gop: u32,
    pub threads: u32,
}

pub struct EncodedFrame {
    pub keyframe: bool,
    pub len: usize,
}

pub struct H264Encoder {
    raw: *mut x264_t,
    picture: x264_picture_t,
    output: x264_picture_t,
    packet: Vec<u8>,
    #[cfg(test)]
    width: i32,
    height: i32,
}

impl H264Encoder {
    pub fn new(
        cfg: &EncoderConfig,
        width: u32,
        height: u32,
    ) -> Result<Self, String> {
        if width < 2 || height < 2 || width % 2 != 0 || height % 2 != 0 {
            return Err(format!("invalid encoder size {width}x{height}"));
        }
        let mut param: x264_param_t = unsafe { std::mem::zeroed() };
        let rc = unsafe {
            x264_param_default_preset(&mut param, c"ultrafast".as_ptr(), c"zerolatency".as_ptr())
        };
        if rc != 0 {
            return Err(format!("x264 default preset failed: {rc}"));
        }

        let mut set = |name: &str, value: String| -> Result<(), String> {
            let cname = CString::new(name).unwrap();
            let cvalue = CString::new(value).unwrap();
            let rc = unsafe { x264_param_parse(&mut param, cname.as_ptr(), cvalue.as_ptr()) };
            if rc < 0 {
                return Err(format!("x264 option {name} rejected ({rc})"));
            }
            Ok(())
        };

        set("threads", cfg.threads.to_string())?;
        set("ref", "1".into())?;
        set("bframes", "0".into())?;
        set("rc-lookahead", "0".into())?;
        set("sync-lookahead", "0".into())?;
        set("keyint", cfg.gop.to_string())?;
        set("min-keyint", cfg.gop.to_string())?;
        set("scenecut", "0".into())?;
        set("crf", cfg.crf.to_string())?;
        set("vbv-maxrate", cfg.bitrate_kbps.to_string())?;
        set("vbv-bufsize", cfg.bitrate_kbps.to_string())?;
        set("repeat-headers", "1".into())?;
        set("annexb", "1".into())?;

        param.i_width = width as i32;
        param.i_height = height as i32;
        param.i_fps_num = cfg.fps;
        param.i_fps_den = 1;
        param.i_timebase_num = 1;
        param.i_timebase_den = cfg.fps;
        param.i_csp = X264_CSP_I420 as i32;
        param.b_vfr_input = 0;

        let profile_rc = unsafe { x264_param_apply_profile(&mut param, c"baseline".as_ptr()) };
        if profile_rc != 0 {
            return Err(format!("x264 baseline profile failed: {profile_rc}"));
        }

        let raw = unsafe { x264_encoder_open(&mut param) };
        if raw.is_null() {
            return Err("x264 encoder open failed".into());
        }

        let mut picture: x264_picture_t = unsafe { std::mem::zeroed() };
        let alloc_rc =
            unsafe { x264_picture_alloc(&mut picture, X264_CSP_I420 as i32, width as i32, height as i32) };
        if alloc_rc != 0 {
            unsafe { x264_encoder_close(raw) };
            return Err(format!("x264 picture alloc failed: {alloc_rc}"));
        }

        Ok(Self {
            raw,
            picture,
            output: unsafe { std::mem::zeroed() },
            packet: Vec::new(),
            #[cfg(test)]
            width: width as i32,
            height: height as i32,
        })
    }

    pub fn packet(&self) -> &[u8] {
        &self.packet
    }

    #[cfg(test)]
    pub fn encode(
        &mut self,
        y: &[u8],
        u: &[u8],
        v: &[u8],
        force_keyframe: bool,
        pts: i64,
    ) -> Result<Option<EncodedFrame>, String> {
        let w = self.width as usize;
        let h = self.height as usize;
        let cw = w.div_ceil(2);
        let ch = h.div_ceil(2);
        if y.len() < w * h || u.len() < cw * ch || v.len() < cw * ch {
            return Err("invalid YUV plane size".into());
        }

        unsafe {
            let stride_y = self.picture.img.i_stride[0] as usize;
            let stride_u = self.picture.img.i_stride[1] as usize;
            let stride_v = self.picture.img.i_stride[2] as usize;
            for row in 0..h {
                ptr::copy_nonoverlapping(
                    y.as_ptr().add(row * w),
                    self.picture.img.plane[0].add(row * stride_y),
                    w,
                );
            }
            for row in 0..ch {
                ptr::copy_nonoverlapping(
                    u.as_ptr().add(row * cw),
                    self.picture.img.plane[1].add(row * stride_u),
                    cw,
                );
                ptr::copy_nonoverlapping(
                    v.as_ptr().add(row * cw),
                    self.picture.img.plane[2].add(row * stride_v),
                    cw,
                );
            }
        }
        self.encode_picture(force_keyframe, pts)
    }

    /// Convert directly into x264's picture planes, avoiding an extra full-frame copy.
    pub fn encode_with<F>(
        &mut self,
        force_keyframe: bool,
        pts: i64,
        fill: F,
    ) -> Result<Option<EncodedFrame>, String>
    where
        F: FnOnce(
            &mut [u8],
            usize,
            &mut [u8],
            usize,
            &mut [u8],
            usize,
        ) -> Result<(), String>,
    {
        let h = self.height as usize;
        let ch = (h + 1) / 2;
        unsafe {
            let stride_y = self.picture.img.i_stride[0] as usize;
            let stride_u = self.picture.img.i_stride[1] as usize;
            let stride_v = self.picture.img.i_stride[2] as usize;
            let y = std::slice::from_raw_parts_mut(self.picture.img.plane[0], stride_y * h);
            let u = std::slice::from_raw_parts_mut(self.picture.img.plane[1], stride_u * ch);
            let v = std::slice::from_raw_parts_mut(self.picture.img.plane[2], stride_v * ch);
            fill(y, stride_y, u, stride_u, v, stride_v)?;
        }
        self.encode_picture(force_keyframe, pts)
    }

    fn encode_picture(
        &mut self,
        force_keyframe: bool,
        pts: i64,
    ) -> Result<Option<EncodedFrame>, String> {
        unsafe {
            self.picture.i_pts = pts;
            self.picture.i_type = if force_keyframe {
                X264_TYPE_IDR as i32
            } else {
                X264_TYPE_AUTO as i32
            };

            let mut nals: *mut x264_nal_t = ptr::null_mut();
            let mut nal_count: i32 = 0;
            let size = x264_encoder_encode(
                self.raw,
                &mut nals,
                &mut nal_count,
                &mut self.picture,
                &mut self.output,
            );
            if size < 0 {
                return Err(format!("x264 encode failed: {size}"));
            }
            self.packet.clear();
            if size == 0 || nal_count <= 0 {
                return Ok(None);
            }

            let mut keyframe = false;
            for i in 0..nal_count {
                let nal = &*nals.add(i as usize);
                if nal.i_payload > 0 && !nal.p_payload.is_null() {
                    let bytes =
                        std::slice::from_raw_parts(nal.p_payload, nal.i_payload as usize);
                    if (nal.i_type & 0x1f) == 5 {
                        keyframe = true;
                    }
                    self.packet.extend_from_slice(bytes);
                }
            }
            if self.packet.is_empty() {
                return Ok(None);
            }
            Ok(Some(EncodedFrame {
                keyframe,
                len: self.packet.len(),
            }))
        }
    }
}

impl Drop for H264Encoder {
    fn drop(&mut self) {
        unsafe {
            x264_picture_clean(&mut self.picture);
            x264_encoder_close(self.raw);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn nal_types(data: &[u8]) -> Vec<u8> {
        let mut types = Vec::new();
        let mut i = 0;
        while i + 3 < data.len() {
            let start = if data[i] == 0 && data[i + 1] == 0 && data[i + 2] == 1 {
                3
            } else if data[i] == 0
                && data[i + 1] == 0
                && data[i + 2] == 0
                && data[i + 3] == 1
            {
                4
            } else {
                i += 1;
                continue;
            };
            let pos = i + start;
            if pos < data.len() {
                types.push(data[pos] & 0x1f);
            }
            i = pos;
        }
        types
    }

    #[test]
    fn encodes_keyframe_with_headers() {
        let cfg = EncoderConfig {
            fps: 30,
            bitrate_kbps: 1000,
            crf: 23,
            gop: 60,
            threads: 1,
        };
        let mut enc = H264Encoder::new(&cfg, 64, 64).unwrap();
        let y = vec![16u8; 64 * 64];
        let u = vec![128u8; 32 * 32];
        let v = vec![128u8; 32 * 32];
        let frame = enc
            .encode(&y, &u, &v, true, 0)
            .unwrap()
            .expect("first frame");
        assert!(frame.keyframe);
        let types = nal_types(enc.packet());
        assert!(types.contains(&7), "missing SPS: {types:?}");
        assert!(types.contains(&8), "missing PPS: {types:?}");
        assert!(types.contains(&5), "missing IDR: {types:?}");

        let p = enc.encode(&y, &u, &v, false, 1).unwrap().expect("second frame");
        assert!(!p.keyframe);
        let forced = enc
            .encode(&y, &u, &v, true, 2)
            .unwrap()
            .expect("forced keyframe");
        assert!(forced.keyframe);
        assert!(nal_types(enc.packet()).contains(&5));
    }
}
