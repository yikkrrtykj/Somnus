//! Tables as they were walked: columns side by side, or rows by their index.

use std::collections::BTreeMap;
use std::net::Ipv4Addr;

use crate::ber::{Oid, Value};
use crate::snmp::{Column, End, Error, Session};

/// What reading one part of a device came to; the words Somnus uses.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Status {
    Complete,
    /// The device has the table, and nothing in it.
    Empty,
    Unsupported,
    Truncated,
    Timeout,
    Error,
    ParseError,
    NotRequested,
}

impl Status {
    pub fn name(self) -> &'static str {
        match self {
            Status::Complete => "complete",
            Status::Empty => "empty",
            Status::Unsupported => "unsupported",
            Status::Truncated => "truncated",
            Status::Timeout => "timeout",
            Status::Error => "error",
            Status::ParseError => "parse_error",
            Status::NotRequested => "not_requested",
        }
    }

    /// All there is was read.
    pub fn usable(self) -> bool {
        matches!(self, Status::Complete | Status::Empty)
    }

    fn rank(self) -> u8 {
        match self {
            Status::Truncated | Status::ParseError => 1,
            Status::Error => 2,
            Status::Timeout => 3,
            _ => 0,
        }
    }

    pub fn worst(self, other: Self) -> Self {
        if other.rank() > self.rank() {
            other
        } else {
            self
        }
    }
}

impl From<Error> for Status {
    fn from(e: Error) -> Self {
        match e {
            Error::Timeout | Error::Canceled => Status::Timeout,
            _ => Status::Error,
        }
    }
}

#[derive(Clone, Copy)]
pub struct Section {
    pub status: Status,
    pub rows: usize,
    pub parse_errors: usize,
    pub error: Option<Error>,
}

impl Section {
    pub fn just(status: Status) -> Self {
        Self {
            status,
            rows: 0,
            parse_errors: 0,
            error: None,
        }
    }

    pub fn complete(rows: usize) -> Self {
        Self {
            rows,
            ..Self::just(Status::Complete)
        }
    }

    pub fn failed(e: Error) -> Self {
        Self {
            error: Some(e),
            ..Self::just(e.into())
        }
    }

    pub fn of(status: Status, error: Option<Error>, rows: usize, parse_errors: usize) -> Self {
        let status = if parse_errors > 0 && status.usable() {
            Status::ParseError
        } else {
            status
        };
        Self {
            status,
            rows,
            parse_errors,
            error,
        }
    }
}

pub fn oid(base: &[u32], tail: &[u32]) -> Oid {
    [base, tail].concat()
}

/// Columns in walk order; those after a failed one are empty.
pub struct Columns {
    /// How long the part of the names before the index is.
    base: Vec<usize>,
    pub data: Vec<Column>,
    pub status: Status,
    pub error: Option<Error>,
}

impl Columns {
    pub fn none(cols: &[&[u32]]) -> Self {
        Self {
            base: cols.iter().map(|c| c.len()).collect(),
            data: vec![vec![]; cols.len()],
            status: Status::Empty,
            error: None,
        }
    }

    pub fn read(s: &mut Session, cols: &[&[u32]], most: usize) -> Self {
        let names: Vec<Oid> = cols.iter().map(|c| c.to_vec()).collect();
        let mut out = Self::none(cols);
        let mut truncated = false;
        for (i, w) in s.walks(&names, most).into_iter().enumerate() {
            out.data[i] = w.rows;
            match w.end {
                End::Complete => out.status = Status::Complete,
                End::Empty => {}
                End::Truncated => truncated = true,
                End::Failed(e) => {
                    out.status = e.into();
                    out.error = Some(e);
                    return out;
                }
            }
        }
        if truncated {
            out.status = Status::Truncated;
        }
        out
    }

    /// Every index there is, in order, with the value each column has for it.
    pub fn each<'a>(&'a self, mut f: impl FnMut(&'a [u32], &[Option<&'a Value>])) {
        let mut next = vec![0; self.data.len()];
        let mut row = vec![None; self.data.len()];
        loop {
            let index = |c: usize, next: &[usize]| {
                self.data[c].get(next[c]).map(|(o, _)| &o[self.base[c]..])
            };
            let Some(first) = (0..next.len()).filter_map(|c| index(c, &next)).min() else {
                return;
            };
            for c in 0..next.len() {
                row[c] = None;
                if index(c, &next) == Some(first) {
                    row[c] = Some(&self.data[c][next[c]].1);
                    next[c] += 1;
                }
            }
            f(first, &row);
        }
    }

    /// Appends the rows of another read of the same columns.
    pub fn append(&mut self, more: Self) {
        for (all, some) in self.data.iter_mut().zip(more.data) {
            all.extend(some);
        }
        if self.status == Status::Empty {
            self.status = more.status;
        } else if more.status != Status::Empty {
            self.status = self.status.worst(more.status);
        }
        self.error = more.error;
    }

    pub fn section(&self, rows: usize, parse_errors: usize) -> Section {
        Section::of(self.status, self.error, rows, parse_errors)
    }
}

/// The value of a column in a row, if it has one.
pub type Cell = Option<Value>;

/// Rows by index, in the order of the indexes.
pub struct Table {
    pub rows: BTreeMap<Oid, Vec<Cell>>,
    pub status: Status,
    pub error: Option<Error>,
}

impl Table {
    pub fn read(s: &mut Session, cols: &[&[u32]], most: usize) -> Self {
        let c = Columns::read(s, cols, most);
        let mut rows = BTreeMap::new();
        c.each(|i, row| {
            rows.insert(i.to_vec(), row.iter().map(|v| v.cloned()).collect());
        });
        Self {
            rows,
            status: c.status,
            error: c.error,
        }
    }

    pub fn same_rows(&self, other: &Self) -> bool {
        self.rows.len() == other.rows.len() && self.rows.keys().eq(other.rows.keys())
    }

    pub fn section(&self, rows: usize, parse_errors: usize) -> Section {
        Section::of(self.status, self.error, rows, parse_errors)
    }
}

/// An index of one number, as an ifIndex is.
pub fn single(index: &[u32]) -> Option<i64> {
    match index {
        [n] if (1..=i32::MAX as u32).contains(n) => Some(i64::from(*n)),
        _ => None,
    }
}

/// Any whole number a value holds.
pub fn whole(v: Option<&Value>) -> Option<i64> {
    match v? {
        Value::Integer(n) => Some(*n),
        Value::Unsigned(n) | Value::Ticks(n) | Value::Counter64(n) => i64::try_from(*n).ok(),
        _ => None,
    }
}

/// A number of 32 bits, signed or not.
pub fn int(v: Option<&Value>) -> Option<i64> {
    whole(v).filter(|n| (-(1 << 31)..1 << 32).contains(n))
}

pub fn cell(row: &[Cell], i: usize) -> Option<&Value> {
    row.get(i)?.as_ref()
}

pub fn exists(v: &Value) -> bool {
    !matches!(v, Value::Missing | Value::EndOfMib)
}

/// Text without control characters and what is no UTF-8.
pub fn printable(b: &[u8]) -> String {
    let mut s = String::with_capacity(b.len());
    for part in b.utf8_chunks() {
        s.extend(
            part.valid()
                .chars()
                .filter(|&c| c >= ' ' && c != '\x7f' && c != '\u{fffd}'),
        );
    }
    let t = s.trim();
    if t.len() == s.len() { s } else { t.to_owned() }
}

pub fn dotted(o: &[u32]) -> String {
    o.iter().map(u32::to_string).collect::<Vec<_>>().join(".")
}

/// Text, a name of an object or an address as text; "" for anything else.
pub fn text(v: Option<&Value>) -> String {
    match v {
        Some(Value::Octets(b)) => printable(b),
        Some(Value::Object(o)) => dotted(o),
        Some(Value::Address(b)) => match <[u8; 4]>::try_from(b.as_slice()) {
            Ok(b) => Ipv4Addr::from(b).to_string(),
            Err(_) => <[u8; 16]>::try_from(b.as_slice())
                .map_or(String::new(), |b| std::net::Ipv6Addr::from(b).to_string()),
        },
        _ => String::new(),
    }
}

/// An IPv4 address, however the device writes it.
pub fn address(v: Option<&Value>) -> Option<Ipv4Addr> {
    text(v).parse().ok()
}

pub type Mac = [u8; 6];

pub fn mac_text(m: Mac) -> String {
    let [a, b, c, d, e, f] = m;
    format!("{a:02x}:{b:02x}:{c:02x}:{d:02x}:{e:02x}:{f:02x}")
}

/// Six bytes as a MAC, "" for any other number of them.
pub fn mac_of(b: &[u8]) -> String {
    b.try_into().map_or(String::new(), mac_text)
}

/// The part of an index that is an address or a MAC, a byte to a number.
pub fn bytes<const N: usize>(index: &[u32]) -> Option<[u8; N]> {
    let mut out = [0; N];
    if index.len() != N {
        return None;
    }
    for (to, &n) in out.iter_mut().zip(index) {
        *to = u8::try_from(n).ok()?;
    }
    Some(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn text_of_a_device() {
        assert_eq!(printable(b" a\x00b\xff\xe4\xb8 \n"), "ab");
        assert_eq!(printable("核心 1\u{fffd}".as_bytes()), "核心 1");
        assert_eq!(text(Some(&Value::Address(vec![10, 0, 0, 1]))), "10.0.0.1");
        assert_eq!(text(Some(&Value::Address(vec![]))), "");
        assert_eq!(text(Some(&Value::Object(vec![1, 3]))), "1.3");
        assert_eq!(mac_of(&[1, 2, 3, 4, 5]), "");
    }

    #[test]
    fn numbers_of_a_device() {
        assert_eq!(int(Some(&Value::Unsigned(1 << 32))), None);
        assert_eq!(int(Some(&Value::Integer(-25))), Some(-25));
        assert_eq!(int(Some(&Value::Octets(vec![1]))), None);
        assert_eq!(single(&[0]), None);
        assert_eq!(single(&[1, 2]), None);
        assert_eq!(single(&[u32::MAX]), None);
        assert_eq!(bytes::<6>(&[2, 0, 0, 0, 0, 256]), None);
    }

    #[test]
    fn columns_with_holes() {
        let v = |n| Value::Integer(n);
        let c = Columns {
            base: vec![2, 1],
            data: vec![
                vec![(vec![1, 1, 5], v(1)), (vec![1, 1, 7], v(2))],
                vec![(vec![9, 6], v(3)), (vec![9, 7], v(4))],
            ],
            status: Status::Complete,
            error: None,
        };
        let mut seen = vec![];
        c.each(|i, r| seen.push((i.to_vec(), int(r[0]), int(r[1]))));
        assert_eq!(
            seen,
            [
                (vec![5], Some(1), None),
                (vec![6], None, Some(3)),
                (vec![7], Some(2), Some(4))
            ]
        );
    }
}
