//! SNMP v2c messages on the wire (RFC 3416, BER). Only what a reader needs:
//! GET and GETBULK out, the answer in. Whatever is not a well-formed answer
//! is `None`; nothing in here can panic on what a device sends.

pub type Oid = Vec<u32>;

pub const INTEGER: u8 = 0x02;
pub const OCTETS: u8 = 0x04;
const NULL: u8 = 0x05;
const OBJECT: u8 = 0x06;
pub const SEQUENCE: u8 = 0x30;
pub const GET: u8 = 0xa0;
pub const BULK: u8 = 0xa5;
pub const RESPONSE: u8 = 0xa2;

#[derive(Clone, Debug, PartialEq)]
pub enum Value {
    Integer(i64),
    /// `Counter32`, `Gauge32`.
    Unsigned(u64),
    Ticks(u64),
    Counter64(u64),
    Octets(Vec<u8>),
    Object(Oid),
    /// `IpAddress`: 4 bytes, also 16 or none.
    Address(Vec<u8>),
    /// noSuchObject, noSuchInstance or null: there is no value.
    Missing,
    EndOfMib,
    Other,
}

pub struct Answer {
    pub id: i32,
    pub status: i64,
    pub vars: Vec<(Oid, Value)>,
}

pub fn put(out: &mut Vec<u8>, tag: u8, body: &[u8]) {
    out.push(tag);
    match body.len() {
        n @ 0..128 => out.push(n as u8),
        n @ 128..256 => out.extend([0x81, n as u8]),
        n => out.extend([0x82, (n >> 8) as u8, n as u8]),
    }
    out.extend_from_slice(body);
}

pub fn put_int(out: &mut Vec<u8>, v: i32) {
    let b = v.to_be_bytes();
    // The fewest bytes that keep the sign.
    let mut at = 0;
    while at < 3 && ((b[at] == 0 && b[at + 1] < 0x80) || (b[at] == 0xff && b[at + 1] >= 0x80)) {
        at += 1;
    }
    put(out, INTEGER, &b[at..]);
}

pub fn put_oid(out: &mut Vec<u8>, oid: &[u32]) {
    let mut b = vec![(oid[0] * 40 + oid[1]) as u8];
    for &v in &oid[2..] {
        for shift in [28, 21, 14, 7] {
            if v >> shift != 0 {
                b.push((v >> shift) as u8 & 0x7f | 0x80);
            }
        }
        b.push(v as u8 & 0x7f);
    }
    put(out, OBJECT, &b);
}

/// A request: `a` and `b` are zero in a GET, non-repeaters and
/// max-repetitions in a GETBULK.
pub fn request(community: &str, pdu: u8, id: i32, repetitions: i32, oids: &[Oid]) -> Vec<u8> {
    let mut list = Vec::with_capacity(oids.len() * 20);
    let mut one = Vec::with_capacity(24);
    for o in oids {
        one.clear();
        put_oid(&mut one, o);
        put(&mut one, NULL, &[]);
        put(&mut list, SEQUENCE, &one);
    }
    let mut body = Vec::with_capacity(list.len() + 16);
    put_int(&mut body, id);
    put_int(&mut body, 0);
    put_int(&mut body, repetitions);
    put(&mut body, SEQUENCE, &list);
    let mut message = Vec::with_capacity(body.len() + 32);
    put_int(&mut message, 1); // v2c
    put(&mut message, OCTETS, community.as_bytes());
    put(&mut message, pdu, &body);
    let mut out = Vec::with_capacity(message.len() + 4);
    put(&mut out, SEQUENCE, &message);
    out
}

/// Takes the next element off `b`: its tag and contents.
pub fn take<'a>(b: &mut &'a [u8]) -> Option<(u8, &'a [u8])> {
    let (&[tag, first], mut rest) = b.split_first_chunk::<2>()?;
    let mut n = usize::from(first);
    if n >= 0x80 {
        let (size, after) = rest.split_at_checked(n & 0x7f)?;
        if size.is_empty() || size.len() > 4 {
            return None;
        }
        n = size.iter().fold(0, |n, &c| n << 8 | usize::from(c));
        rest = after;
    }
    let (body, after) = rest.split_at_checked(n)?;
    *b = after;
    Some((tag, body))
}

fn expect<'a>(b: &mut &'a [u8], tag: u8) -> Option<&'a [u8]> {
    take(b).filter(|t| t.0 == tag).map(|t| t.1)
}

pub fn signed(b: &[u8]) -> Option<i64> {
    if b.is_empty() || b.len() > 8 {
        return None;
    }
    let first = i64::from(b[0] as i8);
    Some(b[1..].iter().fold(first, |v, &c| v << 8 | i64::from(c)))
}

/// Some agents leave out the zero byte before a set top bit, others send
/// more zeros than needed; both mean the same number.
fn unsigned(b: &[u8], most: usize) -> Option<u64> {
    let digits = &b[b.iter().position(|&c| c != 0).unwrap_or(b.len())..];
    if b.is_empty() || digits.len() > most {
        return None;
    }
    Some(digits.iter().fold(0, |v, &c| v << 8 | u64::from(c)))
}

pub fn object(b: &[u8]) -> Option<Oid> {
    let (&first, rest) = b.split_first()?;
    let mut out = Vec::with_capacity(b.len() + 1);
    out.extend([u32::from(first) / 40, u32::from(first) % 40]);
    let (mut v, mut open) = (0u32, false);
    for &c in rest {
        if v >> 25 != 0 {
            return None; // more than 32 bits
        }
        v = v << 7 | u32::from(c & 0x7f);
        open = c & 0x80 != 0;
        if !open {
            out.push(v);
            v = 0;
        }
    }
    (!open && out.len() <= 128).then_some(out)
}

fn value(tag: u8, b: &[u8]) -> Option<Value> {
    Some(match tag {
        INTEGER => Value::Integer(signed(b)?),
        OCTETS => Value::Octets(b.to_vec()),
        // Some agents send an empty one for 0.0.
        OBJECT if b.is_empty() => Value::Object(vec![0, 0]),
        OBJECT => object(b).map_or(Value::Other, Value::Object),
        0x40 => Value::Address(b.to_vec()),
        0x41 | 0x42 => Value::Unsigned(unsigned(b, 4)?),
        0x43 => Value::Ticks(unsigned(b, 4)?),
        0x46 => Value::Counter64(unsigned(b, 8)?),
        NULL | 0x80 | 0x81 => Value::Missing,
        0x82 => Value::EndOfMib,
        _ => Value::Other,
    })
}

pub fn answer(mut packet: &[u8], community: &str) -> Option<Answer> {
    let mut m = expect(&mut packet, SEQUENCE)?;
    if signed(expect(&mut m, INTEGER)?)? != 1 || expect(&mut m, OCTETS)? != community.as_bytes() {
        return None;
    }
    let mut p = expect(&mut m, RESPONSE)?;
    let id = i32::try_from(signed(expect(&mut p, INTEGER)?)?).ok()?;
    let status = signed(expect(&mut p, INTEGER)?)?;
    expect(&mut p, INTEGER)?;
    let mut list = expect(&mut p, SEQUENCE)?;
    let mut vars = Vec::with_capacity(list.len() / 16);
    while !list.is_empty() {
        let mut one = expect(&mut list, SEQUENCE)?;
        let oid = object(expect(&mut one, OBJECT)?)?;
        let (tag, body) = take(&mut one)?;
        vars.push((oid, value(tag, body)?));
    }
    Some(Answer { id, status, vars })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_request_as_net_snmp_writes_it() {
        // snmpget -v2c -c public ... 1.3.6.1.2.1.1.3.0, request id 1
        let want = b"\x30\x26\x02\x01\x01\x04\x06public\xa0\x19\x02\x01\x01\x02\x01\x00\x02\x01\x00\x30\x0e\x30\x0c\x06\x08\x2b\x06\x01\x02\x01\x01\x03\x00\x05\x00";
        assert_eq!(
            request("public", GET, 1, 0, &[vec![1, 3, 6, 1, 2, 1, 1, 3, 0]]),
            want
        );
    }

    #[test]
    fn numbers() {
        assert_eq!(unsigned(&[0xff; 4], 4), Some(u64::from(u32::MAX)));
        assert_eq!(
            unsigned(&[0, 0xff, 0xff, 0xff, 0xff], 4),
            Some(u64::from(u32::MAX))
        );
        assert_eq!(unsigned(&[1, 0, 0, 0, 0], 4), None);
        assert_eq!(unsigned(&[0], 4), Some(0));
        assert_eq!(unsigned(&[], 4), None);
        assert_eq!(unsigned(&[0xff; 8], 8), Some(u64::MAX));
        assert_eq!(signed(&[0xff]), Some(-1));
        assert_eq!(signed(&[0, 0x80]), Some(128));
        for v in [
            0,
            1,
            127,
            128,
            255,
            256,
            65535,
            i32::MAX,
            -1,
            -128,
            -129,
            i32::MIN,
        ] {
            let mut b = vec![];
            put_int(&mut b, v);
            assert_eq!(signed(&b[2..]), Some(i64::from(v)));
        }
    }

    #[test]
    fn objects() {
        for o in [
            vec![1, 3, 6, 1, 4, 1, 28557, 2],
            vec![1, 0, 8802, u32::MAX, 0, 127, 128],
        ] {
            let mut b = vec![];
            put_oid(&mut b, &o);
            assert_eq!(object(&b[2..]), Some(o));
        }
        assert_eq!(object(&[0x2b, 0x81]), None);
        assert_eq!(object(&[0x2b, 0xff, 0xff, 0xff, 0xff, 0x7f]), None);
    }
}
