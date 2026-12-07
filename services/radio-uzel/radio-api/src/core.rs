use std::io::{self, Read, Write};
use std::os::unix::net::UnixStream;

#[allow(dead_code)]
pub const MSG_HELLO: u16 = 1;
pub const MSG_LIST: u16 = 2;
pub const MSG_GET: u16 = 3;
pub const MSG_PUT: u16 = 4;
pub const MSG_INGEST: u16 = 5;
pub const MSG_PLST: u16 = 6;
pub const MSG_SET_TX: u16 = 7;
pub const MSG_GET_TX: u16 = 8;
pub const MSG_STATS: u16 = 9;
pub const MSG_SET_NAME: u16 = 10;
pub const MSG_GET_NAME: u16 = 11;
pub const MSG_GET_RAW_TX: u16 = 12;
pub const MSG_STATION_SET: u16 = 13;
pub const MSG_STATION_TUNE: u16 = 14;

fn put_u16(v: u16) -> [u8; 2] {
    [v as u8, (v >> 8) as u8]
}
fn put_u32(v: u32) -> [u8; 4] {
    [(v & 0xff) as u8, ((v >> 8) & 0xff) as u8, ((v >> 16) & 0xff) as u8, ((v >> 24) & 0xff) as u8]
}
fn get_u32(p: &[u8]) -> u32 {
    p[0] as u32 | (p[1] as u32) << 8 | (p[2] as u32) << 16 | (p[3] as u32) << 24
}

pub fn cmd(sock: &str, ty: u16, payload: &[u8]) -> io::Result<Vec<u8>> {
    let mut s = UnixStream::connect(sock)?;
    let mut frame = Vec::with_capacity(6 + payload.len());
    frame.extend_from_slice(&put_u16(ty));
    frame.extend_from_slice(&put_u32(payload.len() as u32));
    frame.extend_from_slice(payload);
    s.write_all(&frame)?;

    let mut hdr = [0u8; 6];
    s.read_exact(&mut hdr)?;
    let len = get_u32(&hdr[2..]) as usize;
    if len > 4 * 1024 * 1024 {
        return Err(io::Error::new(io::ErrorKind::InvalidData, "frame too large"));
    }
    let mut body = vec![0u8; len];
    s.read_exact(&mut body)?;
    Ok(body)
}

#[allow(dead_code)]
pub fn status_of(resp: &[u8]) -> Option<u8> {
    resp.first().copied()
}

pub struct ListEntry {
    pub id: String,
    pub title: String,
    pub size: u32,
}

pub fn parse_list(resp: &[u8]) -> Vec<ListEntry> {
    let mut out = Vec::new();
    if resp.len() < 5 || resp[0] != 0 {
        return out;
    }
    let count = get_u32(&resp[1..5]) as usize;
    const OFF_TITLE: usize = 5;
    const OFF_ID: usize = 260;
    const ROW: usize = 280;
    for i in 0..count.min(256) {
        let off = 5 + i * ROW;
        if off + ROW > resp.len() {
            break;
        }
        let r = &resp[off..off + ROW];
        let size = get_u32(&r[0..4]);
        let tl = r[4] as usize;
        let title = String::from_utf8_lossy(&r[OFF_TITLE..OFF_TITLE + tl.min(255)]).into_owned();
        let id_len = r[OFF_ID..OFF_ID + 17].iter().position(|&c| c == 0).unwrap_or(17);
        let id = String::from_utf8_lossy(&r[OFF_ID..OFF_ID + id_len.min(17)]).into_owned();
        out.push(ListEntry {
            id,
            title,
            size,
        });
    }
    out
}
