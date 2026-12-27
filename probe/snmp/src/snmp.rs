//! One conversation with one device: GET, and GETBULK walks of one column or
//! of several at once. The rules are those of the Go collector
//! (internal/ingest/snmp: client.go, together.go).

use std::cmp::Ordering;
use std::collections::HashMap;
use std::fmt;
use std::io::ErrorKind;
use std::net::{Ipv4Addr, UdpSocket};
use std::sync::atomic::{AtomicI32, AtomicU64, Ordering::Relaxed};
use std::time::{Duration, Instant};

use crate::ber::{self, Answer, Oid, Value};

/// Tests have their device where no privilege is needed.
#[cfg(not(test))]
const PORT: u16 = 161;
#[cfg(test)]
pub const PORT: u16 = 20_161;

const TIMEOUT: Duration = Duration::from_secs(2);
const TRIES: usize = 2;
/// How many values one request asks for: what a 1500 byte answer holds.
const TOGETHER: usize = 40;
const REPETITIONS: usize = 25;
const MAX_ROWS: usize = 50_000;
const MAX_REQUESTS: usize = 20_000;

#[derive(Debug)]
pub enum Error {
    Timeout,
    Refused,
    Protocol(&'static str),
    Budget,
    Socket,
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Timeout => write!(f, "snmp timeout: no response"),
            Error::Refused => write!(f, "snmp refused: port unreachable"),
            Error::Protocol(s) => write!(f, "snmp protocol: {s}"),
            Error::Budget => write!(f, "snmp budget: too many requests or rows"),
            Error::Socket => write!(f, "snmp transport: socket error"),
        }
    }
}

/// What is known of a device from earlier reads.
#[derive(Default)]
pub struct Memo {
    /// How many rows each column had.
    sizes: HashMap<Oid, usize>,
    /// It does not answer for several columns at once as it should.
    apart: bool,
}

pub struct Session<'a> {
    socket: UdpSocket,
    community: &'a str,
    until: Instant,
    memo: &'a mut Memo,
    repetitions: usize,
    sent: usize,
    buffer: Vec<u8>,
}

static ID: AtomicI32 = AtomicI32::new(0);

pub fn seed_ids(v: i32) {
    ID.store(v, Relaxed);
}

/// Requests sent to all devices since the start.
static SENT: AtomicU64 = AtomicU64::new(0);

pub fn sent() -> u64 {
    SENT.load(Relaxed)
}

type Column = Vec<(Oid, Value)>;

impl<'a> Session<'a> {
    pub fn open(
        to: Ipv4Addr,
        community: &'a str,
        until: Instant,
        memo: &'a mut Memo,
    ) -> Result<Self, Error> {
        let socket = UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)).map_err(|_| Error::Socket)?;
        socket.connect((to, PORT)).map_err(|_| Error::Socket)?;
        Ok(Self {
            socket,
            community,
            until,
            memo,
            repetitions: REPETITIONS,
            sent: 0,
            buffer: vec![0; 65_535],
        })
    }

    fn ask(&mut self, pdu: u8, repetitions: usize, oids: &[Oid]) -> Result<Answer, Error> {
        let mut ids = [0; TRIES];
        for n in 0..TRIES {
            if self.sent >= MAX_REQUESTS {
                return Err(Error::Budget);
            }
            self.sent += 1;
            SENT.fetch_add(1, Relaxed);
            let id = ID.fetch_add(1, Relaxed) & i32::MAX;
            ids[n] = id;
            let packet = ber::request(self.community, pdu, id, repetitions as i32, oids);
            let give_up = self.until.min(Instant::now() + TIMEOUT);
            match self.socket.send(&packet) {
                Ok(_) => {}
                Err(e) if e.kind() == ErrorKind::ConnectionRefused => return Err(Error::Refused),
                Err(_) => return Err(Error::Socket),
            }
            loop {
                let left = give_up.saturating_duration_since(Instant::now());
                if left.is_zero() {
                    break;
                }
                self.socket
                    .set_read_timeout(Some(left))
                    .map_err(|_| Error::Socket)?;
                match self.socket.recv(&mut self.buffer) {
                    // Anything but the answer to one of our tries is left
                    // alone: a late one, a stray one, a damaged one.
                    Ok(len) => {
                        if let Some(a) = ber::answer(&self.buffer[..len], self.community)
                            && ids[..=n].contains(&a.id)
                        {
                            return Ok(a);
                        }
                    }
                    Err(e) => match e.kind() {
                        ErrorKind::WouldBlock | ErrorKind::TimedOut | ErrorKind::Interrupted => {}
                        ErrorKind::ConnectionRefused => return Err(Error::Refused),
                        _ => return Err(Error::Socket),
                    },
                }
            }
            if Instant::now() >= self.until {
                break;
            }
        }
        Err(Error::Timeout)
    }

    /// The values of these objects, in the order asked.
    pub fn get(&mut self, oids: &[Oid]) -> Result<Vec<Value>, Error> {
        let mut out = Vec::with_capacity(oids.len());
        let mut most = TOGETHER;
        while out.len() < oids.len() {
            let some = &oids[out.len()..oids.len().min(out.len() + most)];
            let a = self.ask(ber::GET, 0, some)?;
            if a.status == 1 && some.len() > 1 {
                most = some.len() / 2; // tooBig: fewer at once
                continue;
            }
            if a.status != 0 {
                return Err(Error::Protocol("agent returned an error status"));
            }
            if a.vars.len() != some.len() || a.vars.iter().zip(some).any(|(v, o)| v.0 != *o) {
                return Err(Error::Protocol("response does not match the request"));
            }
            out.extend(a.vars.into_iter().map(|v| v.1));
        }
        Ok(out)
    }

    /// The columns of a table, each in the order of its rows.
    pub fn columns(&mut self, cols: &[Oid]) -> Result<Vec<Column>, Error> {
        if let Some(out) = self.together(cols)? {
            return Ok(out);
        }
        cols.iter().map(|c| self.walk(c)).collect()
    }

    /// How many more rows a column has, as far as known, and one to see its end.
    fn left(&self, col: &Oid, have: usize) -> Option<usize> {
        let size = *self.memo.sizes.get(col)?;
        (size + 1 + size / 16).checked_sub(have).filter(|&n| n > 0)
    }

    fn walk(&mut self, col: &Oid) -> Result<Column, Error> {
        let mut rows: Column = vec![];
        let mut cursor = col.clone();
        loop {
            let n = self
                .left(col, rows.len())
                .map_or(self.repetitions, |n| n.min(self.repetitions));
            let a = self.ask(ber::BULK, n, std::slice::from_ref(&cursor))?;
            if a.status == 1 && self.repetitions > 1 {
                self.repetitions /= 2; // tooBig: fewer rows
                continue;
            }
            if a.status != 0 {
                return Err(Error::Protocol("agent returned an error status"));
            }
            if a.vars.is_empty() || a.vars.len() > n {
                return Err(Error::Protocol(
                    "bulk response size does not match the request",
                ));
            }
            for (oid, v) in a.vars {
                let ended = v == Value::EndOfMib;
                if !ended && oid <= cursor {
                    return Err(Error::Protocol("agent returned a non-increasing OID"));
                }
                if ended || !oid.starts_with(col) {
                    self.memo.sizes.insert(col.clone(), rows.len());
                    return Ok(rows);
                }
                if rows.len() >= MAX_ROWS {
                    return Err(Error::Budget);
                }
                cursor.clone_from(&oid);
                rows.push((oid, v));
            }
        }
    }

    /// Several columns with one request. None: one by one, please; their
    /// sizes are not known yet, or the device cannot do it.
    fn together(&mut self, cols: &[Oid]) -> Result<Option<Vec<Column>>, Error> {
        if self.memo.apart
            || cols.len() < 2
            || cols.iter().any(|c| !self.memo.sizes.contains_key(c))
        {
            return Ok(None);
        }
        let mut out: Vec<Column> = vec![vec![]; cols.len()];
        let mut cursor = cols.to_vec();
        let mut open: Vec<usize> = (0..cols.len()).collect();
        while !open.is_empty() {
            let mut n = (TOGETHER / open.len()).max(1);
            for &i in &open {
                n = n.min(self.left(&cols[i], out[i].len()).unwrap_or(n));
            }
            let from: Vec<Oid> = open.iter().map(|&i| cursor[i].clone()).collect();
            let a = self
                .ask(ber::BULK, n, &from)
                .inspect_err(|_| self.memo.sizes.clear())?;
            if a.status != 0 || a.vars.is_empty() || a.vars.len() > n * open.len() {
                self.memo.apart = true;
                return Ok(None);
            }
            let mut ended = vec![false; cols.len()];
            for (k, (oid, v)) in a.vars.into_iter().enumerate() {
                let i = open[k % open.len()];
                if v == Value::EndOfMib {
                    ended[i] = true;
                    continue;
                }
                if oid.cmp(&cursor[i]) != Ordering::Greater {
                    self.memo.apart = true;
                    return Ok(None);
                }
                cursor[i].clone_from(&oid);
                ended[i] = ended[i] || !oid.starts_with(&cols[i]);
                if ended[i] {
                    continue;
                }
                if out[i].len() >= MAX_ROWS {
                    return Err(Error::Budget);
                }
                out[i].push((oid, v));
            }
            open.retain(|&i| {
                if ended[i] {
                    self.memo.sizes.insert(cols[i].clone(), out[i].len());
                }
                !ended[i]
            });
        }
        Ok(Some(out))
    }
}
