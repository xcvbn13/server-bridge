use std::io::{self, Write};
#[cfg(test)]
use std::io::Read;

pub const HEADER_LEN: usize = 28;
pub const MAGIC: [u8; 4] = *b"SBCF";
pub const VERSION: u8 = 1;
pub const FLAG_KEYFRAME: u8 = 1;
pub const REQUEST_KEYFRAME: [u8; 4] = *b"SBKR";
pub const POINTER_EVENT: [u8; 4] = *b"SBPO";
pub const POINTER_LEN: usize = 8;

pub fn pointer_event(x: u16, y: u16) -> [u8; POINTER_LEN] {
    let mut out = [0u8; POINTER_LEN];
    out[0..4].copy_from_slice(&POINTER_EVENT);
    out[4..6].copy_from_slice(&x.to_le_bytes());
    out[6..8].copy_from_slice(&y.to_le_bytes());
    out
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct FrameHeader {
    pub flags: u8,
    pub width: u32,
    pub height: u32,
    pub payload_len: u32,
    pub pts_us: u64,
}

impl FrameHeader {
    pub fn encode(&self) -> [u8; HEADER_LEN] {
        let mut out = [0u8; HEADER_LEN];
        out[0..4].copy_from_slice(&MAGIC);
        out[4] = VERSION;
        out[5] = self.flags;
        out[8..12].copy_from_slice(&self.width.to_le_bytes());
        out[12..16].copy_from_slice(&self.height.to_le_bytes());
        out[16..20].copy_from_slice(&self.payload_len.to_le_bytes());
        out[20..28].copy_from_slice(&self.pts_us.to_le_bytes());
        out
    }

    #[cfg(test)]
    pub fn decode(data: &[u8]) -> Result<Self, String> {
        if data.len() != HEADER_LEN {
            return Err("short frame header".into());
        }
        if data[0..4] != MAGIC {
            return Err("bad frame magic".into());
        }
        if data[4] != VERSION {
            return Err(format!("unsupported frame version {}", data[4]));
        }
        Ok(Self {
            flags: data[5],
            width: u32::from_le_bytes(data[8..12].try_into().unwrap()),
            height: u32::from_le_bytes(data[12..16].try_into().unwrap()),
            payload_len: u32::from_le_bytes(data[16..20].try_into().unwrap()),
            pts_us: u64::from_le_bytes(data[20..28].try_into().unwrap()),
        })
    }
}

pub fn write_frame(
    writer: &mut impl Write,
    header: FrameHeader,
    payload: &[u8],
) -> io::Result<()> {
    if header.payload_len as usize != payload.len() {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            "frame payload length mismatch",
        ));
    }
    writer.write_all(&header.encode())?;
    writer.write_all(payload)?;
    writer.flush()
}

#[cfg(test)]
pub fn read_frame(reader: &mut impl Read) -> Result<(FrameHeader, Vec<u8>), String> {
    let mut raw = [0u8; HEADER_LEN];
    reader
        .read_exact(&mut raw)
        .map_err(|e| format!("read frame header: {e}"))?;
    let header = FrameHeader::decode(&raw)?;
    let mut payload = vec![0u8; header.payload_len as usize];
    reader
        .read_exact(&mut payload)
        .map_err(|e| format!("read frame payload: {e}"))?;
    Ok((header, payload))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn encodes_and_decodes_header() {
        let header = FrameHeader {
            flags: FLAG_KEYFRAME,
            width: 1920,
            height: 1080,
            payload_len: 1234,
            pts_us: 987654321,
        };
        assert_eq!(FrameHeader::decode(&header.encode()).unwrap(), header);
    }

    #[test]
    fn writes_and_reads_frame() {
        let header = FrameHeader {
            flags: 0,
            width: 640,
            height: 360,
            payload_len: 5,
            pts_us: 42,
        };
        let mut bytes = Vec::new();
        write_frame(&mut bytes, header, b"hello").unwrap();
        let (got, payload) = read_frame(&mut bytes.as_slice()).unwrap();
        assert_eq!(got, header);
        assert_eq!(payload, b"hello");
    }

    #[test]
    fn rejects_bad_magic() {
        let mut raw = [0u8; HEADER_LEN];
        raw[0..4].copy_from_slice(b"NOPE");
        raw[4] = VERSION;
        assert!(FrameHeader::decode(&raw).is_err());
    }
}
