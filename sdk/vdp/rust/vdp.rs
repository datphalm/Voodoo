//! Synchronous VDP v1 on binary stdio. Fields borrow validated JSON from the frame.
use std::collections::BTreeMap;
use std::io::{self, BufRead, Read, Write};

pub type Fields<'a> = BTreeMap<String, &'a str>;
pub type Reply = Result<String, i32>;
pub const INVALID: i32 = -32602;
pub const UNKNOWN: i32 = -32601;
const LIMIT: usize = 1 << 20;

pub fn get<'a>(fields: &Fields<'a>, name: &str) -> &'a str {
    fields.get(name).copied().unwrap_or("")
}

struct Parser<'a>(&'a str);
impl<'a> Parser<'a> {
    fn space(&mut self) { self.0 = self.0.trim_start_matches([' ', '\n', '\t', '\r']); }
    fn take(&mut self, s: &str) -> bool {
        if let Some(tail) = self.0.strip_prefix(s) { self.0 = tail; true } else { false }
    }
    fn hex(&mut self) -> Option<u32> {
        let hex = self.0.get(..4)?;
        if !hex.bytes().all(|b| b.is_ascii_hexdigit()) { return None; }
        self.0 = &self.0[4..];
        u32::from_str_radix(hex, 16).ok()
    }
    fn string(&mut self) -> Option<String> {
        if !self.take("\"") { return None; }
        let mut out = String::new();
        loop {
            let ch = self.0.chars().next()?;
            self.0 = &self.0[ch.len_utf8()..];
            if ch == '"' { return Some(out); }
            if ch < ' ' { return None; }
            if ch != '\\' { out.push(ch); continue; }
            let c = self.0.chars().next()?;
            self.0 = &self.0[c.len_utf8()..];
            out.push(match c {
                '"' | '\\' | '/' => c, 'b' => '\x08', 'f' => '\x0c',
                'r' => '\r', 'n' => '\n', 't' => '\t',
                'u' => {
                    let mut n = self.hex()?;
                    if (0xd800..=0xdbff).contains(&n) {
                        if !self.take("\\u") { return None; }
                        let low = self.hex()?;
                        if !(0xdc00..=0xdfff).contains(&low) { return None; }
                        n = 0x10000 + ((n - 0xd800) << 10) + low - 0xdc00;
                    }
                    char::from_u32(n)?
                }
                _ => return None,
            });
        }
    }
    fn object(&mut self, depth: u8) -> Option<Fields<'a>> {
        if !self.take("{") { return None; }
        let mut fields = Fields::new();
        self.space();
        if self.take("}") { return Some(fields); }
        loop {
            self.space();
            let key = self.string()?;
            self.space();
            if !self.take(":") || fields.len() >= 4096 { return None; }
            self.space();
            let start = self.0;
            self.value(depth + 1)?;
            if fields.insert(key, &start[..start.len() - self.0.len()]).is_some() { return None; }
            self.space();
            if self.take("}") { return Some(fields); }
            if !self.take(",") { return None; }
        }
    }
    fn digits(&mut self) -> Option<()> {
        let n = self.0.len();
        self.0 = self.0.trim_start_matches(|c: char| c.is_ascii_digit());
        (self.0.len() < n).then_some(())
    }
    fn value(&mut self, depth: u8) -> Option<()> {
        if depth > 32 { return None; }
        if self.0.starts_with('"') { return self.string().map(drop); }
        if self.0.starts_with('{') { return self.object(depth).map(drop); }
        if self.take("[") {
            self.space();
            if self.take("]") { return Some(()); }
            loop {
                self.space();
                self.value(depth + 1)?;
                self.space();
                if self.take("]") { return Some(()); }
                if !self.take(",") { return None; }
            }
        }
        if self.take("null") || self.take("true") || self.take("false") { return Some(()); }
        self.take("-");
        if !self.take("0") { self.digits()?; }
        if self.take(".") { self.digits()?; }
        if self.take("e") || self.take("E") {
            if !self.take("+") { self.take("-"); }
            self.digits()?;
        }
        Some(())
    }
}

pub fn object(s: &str) -> Result<Fields<'_>, i32> {
    let mut p = Parser(s);
    p.space();
    let fields = p.object(0).ok_or(INVALID)?;
    p.space();
    if p.0.is_empty() { Ok(fields) } else { Err(INVALID) }
}
pub fn text(s: &str) -> Result<String, i32> { Parser(s).string().ok_or(INVALID) }

fn send(out: &mut impl Write, id: &str, reply: Reply) -> io::Result<()> {
    let body = match reply {
        Ok(result) => {
            if result.len() > LIMIT { return Err(io::ErrorKind::InvalidData.into()); }
            let mut p = Parser(&result); p.space();
            p.value(0).ok_or(io::ErrorKind::InvalidData)?; p.space();
            if !p.0.is_empty() { return Err(io::ErrorKind::InvalidData.into()); }
            format!(r#""result":{result}"#)
        }
        Err(code) => {
            let msg = match code { INVALID => "invalid parameters", UNKNOWN => "unsupported method",
                -32001 => "unauthorized session", _ => "driver error" };
            format!(r#""error":{{"code":{code},"message":"{msg}"}}"#)
        }
    };
    let data = format!(r#"{{"jsonrpc":"2.0","id":{id},{body}}}"#);
    frame(out, &data)
}

fn frame(out: &mut impl Write, data: &str) -> io::Result<()> {
    if data.len() > LIMIT { return Err(io::ErrorKind::InvalidData.into()); }
    out.write_all(&(data.len() as u32).to_le_bytes())?;
    out.write_all(data.as_bytes())?;
    out.flush()
}

/// Send a JSON object containing subscription and event from the handler.
pub fn emit(params: &str) -> io::Result<()> {
    object(params).map_err(|_| io::ErrorKind::InvalidData)?;
    let data = format!(r#"{{"jsonrpc":"2.0","method":"event.emit","params":{params}}}"#);
    frame(&mut io::stdout().lock(), &data)
}

/// Handle vdp.close by restoring outstanding receipts, including on unexpected EOF.
pub fn serve(driver: &str, methods: &[&str], mut handle: impl FnMut(&str, &Fields) -> Reply) -> io::Result<()> {
    let bad = || io::Error::from(io::ErrorKind::InvalidData);
    let session = std::env::var("VOODOO_VDP_SESSION").map_err(|_| bad())?;
    let token = std::env::var("VOODOO_VDP_TOKEN").map_err(|_| bad())?;
    let valid = |s: &str| (1..=128).contains(&s.len()) && s != "." && s != ".." &&
        s.bytes().all(|b| b.is_ascii_alphanumeric() || b"-_.".contains(&b));
    if !valid(driver) || !methods.iter().all(|m| valid(m)) || !(1..=128).contains(&session.len()) ||
        !(16..=512).contains(&token.len()) || session.contains(['\r','\n']) || token.contains(['\r','\n']) { return Err(bad()); }
    let caps = methods.iter().map(|m| format!(r#"{{"name":"{m}","version":1}}"#)).collect::<Vec<_>>().join(",");
    let (mut input, mut out) = (io::stdin().lock(), io::stdout());
    let mut ready = false;
    let result = (|| loop {
        if input.fill_buf()?.is_empty() && ready { return Ok(()); }
        let mut header = [0; 4];
        input.read_exact(&mut header)?;
        let n = u32::from_le_bytes(header) as usize;
        if !(1..=LIMIT).contains(&n) { return Err(bad()); }
        let mut data = vec![0; n];
        input.read_exact(&mut data)?;
        let req = object(std::str::from_utf8(&data).map_err(|_| bad())?).map_err(|_| bad())?;
        let id = get(&req,"id");
        let method = text(get(&req,"method")).map_err(|_| bad())?;
        let p = object(get(&req,"params")).map_err(|_| bad())?;
        if req.len()!=4 || text(get(&req,"jsonrpc")).as_deref() != Ok("2.0") || id.len()>128 ||
            (!id.starts_with('"') && id.parse::<i64>().is_err()) || method.trim()!=method ||
            !(1..=128).contains(&method.len()) { return Err(bad()); }
        if !ready {
            let supplied = text(get(&p,"token")).unwrap_or_default();
            let diff = token.bytes().zip(supplied.bytes()).fold(0, |d,(x,y)| d | (x ^ y));
            if method!="vdp.hello" || p.len()!=3 || get(&p,"version")!="1" ||
                text(get(&p,"session")).as_ref()!=Ok(&session) || supplied.len()!=token.len() || diff!=0 {
                send(&mut out,id,Err(-32001))?;
                return Err(bad());
            }
            ready = true;
            send(&mut out,id,Ok(format!(r#"{{"driver":"{driver}","version":1,"capabilities":[{caps}]}}"#)))?;
        } else if method=="vdp.close" && !p.is_empty() {
            send(&mut out,id,Err(INVALID))?;
        } else if method=="vdp.close" {
            ready = false;
            let reply = handle(&method,&p);
            let failed = reply.is_err();
            send(&mut out,id,reply)?;
            return if failed { Err(bad()) } else { Ok(()) };
        } else {
            send(&mut out,id,handle(&method,&p))?;
        }
    })();
    if ready { handle("vdp.close",&Fields::new()).map_err(|_| bad())?; }
    result
}
