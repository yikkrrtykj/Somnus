//! One conversation with one device: GET, and GETBULK walks of one column or
//! of several at once. The rules are those of the collector in Go
//! (internal/ingest/snmp: client.go, together.go), request for request.

use std::collections::HashMap;
use std::fmt;
use std::io::ErrorKind;
use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr, TcpStream, UdpSocket};
use std::sync::atomic::{AtomicI32, AtomicU64, Ordering::Relaxed};
use std::sync::{Arc, Condvar, Mutex, PoisonError};
use std::time::{Duration, Instant};

use crate::ber::{self, Answer, Oid, Value};

/// Tests have their device where no privilege is needed.
#[cfg(not(test))]
pub const PORT: u16 = 161;
#[cfg(test)]
pub const PORT: u16 = 20_161;

/// How many values one request asks for: what a 1500 byte answer holds.
const TOGETHER: usize = 40;

#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Error {
    Timeout,
    /// Whoever asked for the read has hung up.
    Canceled,
    Refused,
    Protocol(&'static str),
    Budget,
    Socket,
}

impl Error {
    /// The category, as Somnus knows them.
    pub fn category(self) -> &'static str {
        match self {
            Error::Timeout => "timeout",
            Error::Canceled => "canceled",
            Error::Refused => "refused",
            Error::Protocol(_) => "protocol",
            Error::Budget => "budget",
            Error::Socket => "transport",
        }
    }
}

impl fmt::Display for Error {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Error::Timeout => write!(f, "snmp timeout: no response"),
            Error::Canceled => write!(f, "snmp canceled: nobody waits for it"),
            Error::Refused => write!(f, "snmp refused: port unreachable"),
            Error::Protocol(s) => write!(f, "snmp protocol: {s}"),
            Error::Budget => write!(f, "snmp budget: too many requests or rows"),
            Error::Socket => write!(f, "snmp transport: socket error"),
        }
    }
}

/// What one conversation may take.
#[derive(Clone, Copy)]
pub struct Limits {
    /// Of one try.
    pub timeout: Duration,
    pub tries: usize,
    pub repetitions: usize,
    /// Objects in one GET.
    pub objects: usize,
    /// Rows and requests of one walk.
    pub rows: usize,
    pub steps: usize,
    /// Of the whole conversation.
    pub requests: u64,
    pub bytes: u64,
}

impl Default for Limits {
    fn default() -> Self {
        Self {
            timeout: Duration::from_secs(2),
            tries: 2,
            repetitions: 25,
            objects: TOGETHER,
            rows: 50_000,
            steps: 9000,
            requests: 20_000,
            bytes: 32 << 20,
        }
    }
}

/// What is known of a device from earlier reads.
#[derive(Default)]
pub struct Memo {
    /// How many rows each column had. None: they are not counted.
    pub sizes: Option<HashMap<Oid, usize>>,
    /// It does not answer for several columns at once as it should.
    pub apart: bool,
}

impl Memo {
    pub fn counting() -> Self {
        Self {
            sizes: Some(HashMap::new()),
            apart: false,
        }
    }
}

/// The way to one device. Two conversations with it take turns, request by
/// request, so that it has one to work on at a time; but none waits long for
/// the other, whose request may never be answered.
#[derive(Default)]
pub struct Line {
    busy: Mutex<bool>,
    free: Condvar,
}

const LINE_WAIT: Duration = Duration::from_millis(200);

struct OnLine<'a>(&'a Line);

impl Line {
    fn take(&self) -> OnLine<'_> {
        let busy = self.busy.lock().unwrap_or_else(PoisonError::into_inner);
        let (mut busy, _) = self
            .free
            .wait_timeout_while(busy, LINE_WAIT, |b| *b)
            .unwrap_or_else(PoisonError::into_inner);
        *busy = true;
        OnLine(self)
    }
}

impl Drop for OnLine<'_> {
    fn drop(&mut self) {
        *self.0.busy.lock().unwrap_or_else(PoisonError::into_inner) = false;
        self.0.free.notify_one();
    }
}

pub struct Session<'a> {
    socket: UdpSocket,
    pub community: String,
    until: Instant,
    pub limits: Limits,
    pub memo: Memo,
    line: Option<Arc<Line>>,
    /// The connection of whoever waits for the answer.
    peer: Option<&'a TcpStream>,
    repetitions: usize,
    /// How long the last answer took, and what is left of the time to rest.
    took: Duration,
    spare: Duration,
    /// Requests, bytes sent, bytes received.
    pub usage: [u64; 3],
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

pub type Column = Vec<(Oid, Value)>;

/// How a walk ended.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum End {
    Complete,
    Empty,
    /// A limit stopped it.
    Truncated,
    /// An error did; the rows are not all.
    Failed(Error),
}

pub struct Walk {
    pub rows: Column,
    pub end: End,
}

fn whole(rows: &Column) -> End {
    if rows.is_empty() {
        End::Empty
    } else {
        End::Complete
    }
}

const MIN_REST: Duration = Duration::from_millis(5);
const MAX_REST: Duration = Duration::from_millis(100);

impl<'a> Session<'a> {
    pub fn open(
        to: SocketAddr,
        community: &str,
        until: Instant,
        limits: Limits,
    ) -> Result<Self, Error> {
        let own: IpAddr = if to.is_ipv4() {
            Ipv4Addr::UNSPECIFIED.into()
        } else {
            Ipv6Addr::UNSPECIFIED.into()
        };
        let socket = UdpSocket::bind((own, 0)).map_err(|_| Error::Socket)?;
        socket.connect(to).map_err(|_| Error::Socket)?;
        Ok(Self {
            socket,
            community: community.to_owned(),
            until,
            limits,
            memo: Memo::default(),
            line: None,
            peer: None,
            repetitions: limits.repetitions,
            took: Duration::ZERO,
            spare: Duration::ZERO,
            usage: [0; 3],
            buffer: vec![0; 65_535],
        })
    }

    pub fn on(mut self, line: Arc<Line>) -> Self {
        self.line = Some(line);
        self
    }

    pub fn waited_for_by(mut self, peer: Option<&'a TcpStream>) -> Self {
        self.peer = peer;
        self
    }

    /// Spreads the requests: before each one it rests about as long as the
    /// device worked on the last. All rests together stay below `total`.
    pub fn space(&mut self, total: Duration) {
        self.spare = total;
    }

    /// Why nothing more can be asked, if so.
    pub fn over(&self) -> Option<Error> {
        if self.gone() {
            Some(Error::Canceled)
        } else if Instant::now() >= self.until {
            Some(Error::Timeout)
        } else {
            None
        }
    }

    fn gone(&self) -> bool {
        let Some(c) = self.peer else { return false };
        if c.set_nonblocking(true).is_err() {
            return true;
        }
        let ended = match c.peek(&mut [0]) {
            Ok(n) => n == 0,
            Err(e) => !matches!(e.kind(), ErrorKind::WouldBlock | ErrorKind::Interrupted),
        };
        c.set_nonblocking(false).is_err() || ended
    }

    pub fn spent(&self) -> bool {
        self.usage[0] >= self.limits.requests || self.usage[2] >= self.limits.bytes
    }

    fn rest(&mut self) {
        let d = self.took.clamp(MIN_REST, MAX_REST).min(self.spare / 8);
        if self.took.is_zero() || d.is_zero() {
            return;
        }
        self.spare -= d;
        std::thread::sleep(d.min(self.until.saturating_duration_since(Instant::now())));
    }

    fn ask(&mut self, pdu: u8, repetitions: usize, oids: &[Oid]) -> Result<Answer, Error> {
        if self.spent() {
            return Err(Error::Budget);
        }
        self.rest();
        if let Some(e) = self.over() {
            return Err(e);
        }
        let begun = Instant::now();
        let answer = self.exchange(pdu, repetitions, oids);
        self.took = begun.elapsed();
        if self.usage[2] > self.limits.bytes {
            return Err(Error::Budget);
        }
        answer
    }

    fn exchange(&mut self, pdu: u8, repetitions: usize, oids: &[Oid]) -> Result<Answer, Error> {
        let mut ids = Vec::with_capacity(self.limits.tries);
        let line = self.line.clone();
        for _ in 0..self.limits.tries {
            let id = ID.fetch_add(1, Relaxed) & i32::MAX;
            ids.push(id);
            let packet = ber::request(&self.community, pdu, id, repetitions as i32, oids);
            let _turn = line.as_ref().map(|l| l.take());
            let give_up = self.until.min(Instant::now() + self.limits.timeout);
            SENT.fetch_add(1, Relaxed);
            self.usage[0] += 1;
            match self.socket.send(&packet) {
                Ok(n) => self.usage[1] += n as u64,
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
                        self.usage[2] += len as u64;
                        if let Some(a) = ber::answer(&self.buffer[..len], &self.community)
                            && ids.contains(&a.id)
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
        self.get_some(oids).map_err(|(_, e)| e)
    }

    /// The same; of a read that failed on the way, what there was before.
    pub fn get_some(&mut self, oids: &[Oid]) -> Result<Vec<Value>, (Vec<Value>, Error)> {
        let mut out = Vec::with_capacity(oids.len());
        let mut most = self.limits.objects;
        while out.len() < oids.len() {
            let some = &oids[out.len()..oids.len().min(out.len() + most)];
            let a = match self.ask(ber::GET, 0, some) {
                Ok(a) => a,
                Err(e) => return Err((out, e)),
            };
            if a.status == 1 && some.len() > 1 {
                most = some.len() / 2; // tooBig: fewer at once
                continue;
            }
            if a.status != 0 {
                return Err((out, Error::Protocol("agent returned an error status")));
            }
            if a.vars.len() != some.len() || a.vars.iter().zip(some).any(|(v, o)| v.0 != *o) {
                return Err((out, Error::Protocol("response does not match the request")));
            }
            out.extend(a.vars.into_iter().map(|v| v.1));
        }
        Ok(out)
    }

    /// The columns of a table, each in the order of its rows, or nothing.
    pub fn columns(&mut self, cols: &[Oid]) -> Result<Vec<Column>, Error> {
        let mut out = Vec::with_capacity(cols.len());
        for w in self.walks(cols, 0) {
            match w.end {
                End::Failed(e) => return Err(e),
                End::Truncated => return Err(Error::Budget),
                End::Complete | End::Empty => out.push(w.rows),
            }
        }
        Ok(out)
    }

    /// Walks columns of one table. A failed one is the last. No more than
    /// `most` rows of each (0: the limit of the conversation).
    pub fn walks(&mut self, cols: &[Oid], most: usize) -> Vec<Walk> {
        let most = if most == 0 {
            self.limits.rows
        } else {
            most.min(self.limits.rows)
        };
        let mut out = self.together(cols, most).unwrap_or_default();
        while out.len() < cols.len() && !matches!(out.last(), Some(w) if failed(w)) {
            let w = self.walk(&cols[out.len()], most);
            out.push(w);
        }
        if let Some(n) = out.iter().position(failed) {
            out.truncate(n + 1);
        }
        out
    }

    /// Fewer rows with one request, for tables a device is slow to answer.
    /// Gives what `usual` takes to end it.
    pub fn gentle(&mut self, most: usize) -> (usize, usize) {
        let was = self.repetitions;
        self.repetitions = was.min(most);
        (was, self.repetitions)
    }

    pub fn usual(&mut self, (was, low): (usize, usize)) {
        // Unless a tooBig answer lowered it for good.
        if self.repetitions == low {
            self.repetitions = was;
        }
    }

    /// How many more rows a column has, as far as known, and one to see its end.
    fn left(&self, col: &Oid, have: usize) -> Option<usize> {
        let size = *self.memo.sizes.as_ref()?.get(col)?;
        (size + 1 + size / 16).checked_sub(have).filter(|&n| n > 0)
    }

    fn sized(&mut self, col: &Oid, size: Option<usize>) {
        if let Some(sizes) = &mut self.memo.sizes {
            match size {
                Some(n) => sizes.insert(col.clone(), n),
                None => sizes.remove(col),
            };
        }
    }

    fn walk(&mut self, col: &Oid, most: usize) -> Walk {
        let mut rows = vec![];
        let end = self.steps(col, most, &mut rows);
        let known = matches!(end, End::Complete | End::Empty);
        self.sized(col, known.then_some(rows.len()));
        Walk { rows, end }
    }

    fn steps(&mut self, col: &Oid, most: usize, rows: &mut Column) -> End {
        let mut cursor = col.clone();
        for _ in 0..self.limits.steps {
            let n = self
                .left(col, rows.len())
                .map_or(self.repetitions, |n| n.min(self.repetitions));
            let a = match self.ask(ber::BULK, n, std::slice::from_ref(&cursor)) {
                Ok(a) => a,
                Err(e) => return End::Failed(e),
            };
            if a.status == 1 && self.repetitions > 1 {
                self.repetitions /= 2; // tooBig: fewer rows
                continue;
            }
            let odd = |s| End::Failed(Error::Protocol(s));
            if a.status != 0 {
                return odd("agent returned an error status");
            }
            if a.vars.is_empty() || a.vars.len() > n {
                return odd("bulk response size does not match the request");
            }
            for (oid, v) in a.vars {
                if v == Value::EndOfMib {
                    return whole(rows);
                }
                // Before the end is looked for: one that goes back is broken.
                if oid <= cursor {
                    return odd("agent returned a non-increasing OID");
                }
                if !oid.starts_with(col) {
                    return whole(rows);
                }
                if rows.len() >= most {
                    return End::Truncated;
                }
                cursor.clone_from(&oid);
                rows.push((oid, v));
            }
        }
        End::Truncated
    }

    /// Several columns with one request. None: one by one, please; their
    /// sizes are not known yet, or the device cannot do it.
    fn together(&mut self, cols: &[Oid], most: usize) -> Option<Vec<Walk>> {
        let sizes = self.memo.sizes.as_ref()?;
        if self.memo.apart
            || cols.len() < 2
            || cols.iter().any(|c| sizes.get(c).is_none_or(|&n| n > most))
        {
            return None;
        }
        let values = if self.repetitions < self.limits.repetitions {
            self.repetitions // gentle, or after a tooBig answer
        } else {
            TOGETHER
        };
        let mut out: Vec<Walk> = cols
            .iter()
            .map(|_| Walk {
                rows: vec![],
                end: End::Empty,
            })
            .collect();
        let mut cursor = cols.to_vec();
        let mut open: Vec<usize> = (0..cols.len()).collect();
        while !open.is_empty() {
            let mut n = (values / open.len()).max(1);
            for &i in &open {
                n = n.min(self.left(&cols[i], out[i].rows.len()).unwrap_or(n));
            }
            let from: Vec<Oid> = open.iter().map(|&i| cursor[i].clone()).collect();
            let a = match self.ask(ber::BULK, n, &from) {
                Ok(a) => a,
                Err(e) => {
                    for &i in &open {
                        out[i].end = End::Failed(e);
                        self.sized(&cols[i], None);
                    }
                    return Some(out);
                }
            };
            if a.status != 0 || a.vars.is_empty() || a.vars.len() > n * open.len() {
                self.memo.apart = true;
                return None;
            }
            let mut ended = vec![false; cols.len()];
            for (k, (oid, v)) in a.vars.into_iter().enumerate() {
                let i = open[k % open.len()];
                if v == Value::EndOfMib {
                    ended[i] = true;
                    continue;
                }
                // Also past the end of a column: an answer that leaves out
                // the columns that ended puts the others in the wrong place.
                if oid <= cursor[i] {
                    self.memo.apart = true;
                    return None;
                }
                cursor[i].clone_from(&oid);
                ended[i] = ended[i] || !oid.starts_with(&cols[i]);
                if ended[i] {
                    continue;
                }
                if out[i].rows.len() >= most {
                    return None;
                }
                out[i].rows.push((oid, v));
            }
            for &i in open.iter().filter(|&&i| ended[i]) {
                out[i].end = whole(&out[i].rows);
                self.sized(&cols[i], Some(out[i].rows.len()));
            }
            open.retain(|&i| !ended[i]);
        }
        Some(out)
    }
}

fn failed(w: &Walk) -> bool {
    matches!(w.end, End::Failed(_))
}
