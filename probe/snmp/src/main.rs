//! somnus-snmp reads switches and firewalls by SNMP: for Prometheus in place
//! of the SNMP Exporter, with the same address, parameters, metric names and
//! labels, so that the stored history goes on; and for Somnus everything else
//! a device has to say (device). ../README.md says what it does and what it
//! leaves to Somnus.
//!
//! A thread for each connection; Prometheus keeps one per target.

mod ber;
mod device;
#[path = "../../src/http.rs"]
mod http;
mod modules;
mod snmp;

use std::collections::HashMap;
use std::fmt::Write as _;
use std::io::{self, Read, Write};
use std::net::{IpAddr, Ipv4Addr, SocketAddr, TcpListener, TcpStream};
use std::panic::{AssertUnwindSafe, catch_unwind};
use std::sync::atomic::{AtomicU64, AtomicUsize, Ordering::Relaxed};
use std::sync::{Arc, Condvar, Mutex, MutexGuard, PoisonError};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use device::Question;
use http::{Parsed, Request};
use snmp::{Limits, Line, Memo, Session};

const VERSION: &str = match option_env!("SOMNUS_VERSION") {
    Some(v) => v,
    None => "dev",
};

/// What is remembered of a device is learnt anew after this time.
const HOLD: Duration = Duration::from_hours(1);
const MAX_CONNECTIONS: usize = 1024;
/// Prometheus keeps its connections for five minutes.
const IDLE: Duration = Duration::from_mins(30);

fn lock<T>(m: &Mutex<T>) -> MutexGuard<'_, T> {
    m.lock().unwrap_or_else(PoisonError::into_inner)
}

/// What is known of a device, and since when.
type Known = (Memo, Instant);

/// A device: Prometheus reads it once at a time.
struct Agent {
    /// None while it is being read.
    known: Mutex<Option<Known>>,
    free: Condvar,
    used: Mutex<Instant>,
    /// Shared with the reads for Somnus.
    line: Arc<Line>,
}

/// What reads for Somnus have learnt of a device, and when it was last used.
type Learnt = (Mutex<device::Memo>, Mutex<Instant>);

/// The right to read a device. What was learnt goes back when the read ends,
/// however it ends.
struct Turn<'a>(&'a Agent, Known);

impl Drop for Turn<'_> {
    fn drop(&mut self) {
        let memo = std::mem::replace(&mut self.1.0, Memo::counting());
        *lock(&self.0.known) = Some((memo, self.1.1));
        self.0.free.notify_one();
    }
}

impl Agent {
    fn new() -> Self {
        let now = Instant::now();
        Self {
            known: Mutex::new(Some((Memo::counting(), now))),
            free: Condvar::new(),
            used: Mutex::new(now),
            line: Arc::default(),
        }
    }

    fn turn(&self, until: Instant) -> Option<Turn<'_>> {
        let left = until.saturating_duration_since(Instant::now());
        let (mut g, _) = self
            .free
            .wait_timeout_while(lock(&self.known), left, |k| k.is_none())
            .unwrap_or_else(PoisonError::into_inner);
        let known = g.take()?;
        let now = Instant::now();
        *lock(&self.used) = now;
        Some(Turn(
            self,
            if now - known.1 < HOLD {
                known
            } else {
                (Memo::counting(), now)
            },
        ))
    }
}

#[derive(Default)]
struct Server {
    /// Community by name. None until Somnus has said them.
    auths: Mutex<Option<HashMap<String, String>>>,
    told: Condvar,
    agents: Mutex<HashMap<IpAddr, Arc<Agent>>>,
    /// By the name Somnus gives them.
    learnt: Mutex<HashMap<String, Arc<Learnt>>>,
    connections: AtomicUsize,
    read: AtomicU64,
    failed: AtomicU64,
    /// Reads for Somnus.
    asked: AtomicU64,
}

/// "NAME COMMUNITY" to a line, both percent-encoded.
fn auths(body: &[u8]) -> Option<HashMap<String, String>> {
    str::from_utf8(body)
        .ok()?
        .lines()
        .map(|l| {
            let (name, community) = l.split_once(' ')?;
            Some((http::unescape(name)?, http::unescape(community)?))
                .filter(|(n, c)| !n.is_empty() && !c.is_empty() && c.len() <= 255)
        })
        .collect()
}

impl Server {
    fn agent(&self, to: IpAddr) -> Arc<Agent> {
        let mut all = lock(&self.agents);
        if !all.contains_key(&to) {
            all.retain(|_, a| Arc::strong_count(a) > 1 || lock(&a.used).elapsed() < 2 * HOLD);
        }
        Arc::clone(all.entry(to).or_insert_with(|| Arc::new(Agent::new())))
    }

    /// What was learnt under this name before. Somnus takes a new name when
    /// it starts and for a device that comes back to its configuration.
    fn learnt(&self, name: &str) -> Arc<Learnt> {
        let mut all = lock(&self.learnt);
        if !all.contains_key(name) {
            all.retain(|_, m| Arc::strong_count(m) > 1 || lock(&m.1).elapsed() < 2 * HOLD);
        }
        let new = || Arc::new((Mutex::default(), Mutex::new(Instant::now())));
        let one = Arc::clone(all.entry(name.to_owned()).or_insert_with(new));
        *lock(&one.1) = Instant::now();
        one
    }

    /// Reads a device for Somnus.
    fn read(&self, r: &Request, peer: Option<&TcpStream>) -> (u16, String) {
        let Some(q) = Question::parse(&r.body) else {
            return (400, "not a question\n".into());
        };
        let until = Instant::now() + q.patience;
        let mut s = match Session::open(q.to, &q.community, until, q.limits) {
            Ok(s) => s.waited_for_by(peer),
            Err(e) => return (500, format!("{e}\n")),
        };
        if q.memo.is_empty() {
            return (
                200,
                device::answer(&q, &mut s, &mut device::Memo::default()),
            );
        }
        let mut s = s.on(Arc::clone(&self.agent(q.to.ip()).line));
        let learnt = self.learnt(&q.memo);
        // Of a read that went wrong in here nothing is kept.
        let mut m = learnt.0.lock().unwrap_or_else(|broken| {
            learnt.0.clear_poison();
            let mut m = broken.into_inner();
            *m = device::Memo::default();
            m
        });
        (200, device::answer(&q, &mut s, &mut m))
    }

    /// The community of this name. Right after the start Somnus may not have
    /// said them yet: that is worth waiting for.
    fn community(&self, name: &str, until: Instant) -> Option<String> {
        let left = until.saturating_duration_since(Instant::now());
        let (g, _) = self
            .told
            .wait_timeout_while(lock(&self.auths), left, |a| a.is_none())
            .unwrap_or_else(PoisonError::into_inner);
        g.as_ref()?.get(name).cloned()
    }

    fn scrape(&self, r: &Request) -> (u16, String) {
        let parts = modules::parts(r.param("module"));
        let (Ok(to), false) = (r.param("target").parse::<Ipv4Addr>(), parts.is_empty()) else {
            return (400, "unknown module or target\n".into());
        };
        let patience = r
            .patience
            .filter(|s| *s > 0.5 && *s < 600.0)
            .unwrap_or(10.0);
        let until = Instant::now() + Duration::from_secs_f64(patience - 0.5);
        let Some(community) = self.community(r.param("auth"), until) else {
            return (503, "unknown auth\n".into());
        };
        let agent = self.agent(to.into());
        let Some(mut turn) = agent.turn(until) else {
            return (500, "snmp timeout: the device is still being read\n".into());
        };
        let mut page = String::new();
        let to = SocketAddr::from((to, snmp::PORT));
        let read = Session::open(to, &community, until, Limits::default()).and_then(|s| {
            let mut s = s.on(Arc::clone(&agent.line));
            s.memo = std::mem::replace(&mut turn.1.0, Memo::counting());
            let read = parts
                .iter()
                .try_for_each(|m| modules::read(&mut s, m, &mut page));
            turn.1.0 = s.memo;
            read
        });
        match read {
            Ok(()) => (200, page),
            Err(e) => (500, format!("{e}\n")),
        }
    }

    fn handle(&self, r: &Request, peer: Option<&TcpStream>) -> (u16, String) {
        // One read that goes wrong in here is one failed read.
        let whole = |f: &dyn Fn() -> (u16, String)| {
            catch_unwind(AssertUnwindSafe(f)).unwrap_or_else(|_| (500, "internal error\n".into()))
        };
        match (r.method.as_str(), r.path.as_str()) {
            ("GET", "/snmp") => {
                let a = whole(&|| self.scrape(r));
                let n = if a.0 == 200 { &self.read } else { &self.failed };
                n.fetch_add(1, Relaxed);
                a
            }
            ("POST", "/v1/device") => {
                self.asked.fetch_add(1, Relaxed);
                whole(&|| self.read(r, peer))
            }
            ("POST", "/v1/auths") => match auths(&r.body) {
                Some(a) => {
                    *lock(&self.auths) = Some(a);
                    self.told.notify_all();
                    (200, "ok\n".into())
                }
                None => (400, "NAME COMMUNITY to a line\n".into()),
            },
            ("GET", "/metrics") => (200, self.own_metrics()),
            ("GET", "/-/healthy") => (200, "ok\n".into()),
            (_, "/snmp" | "/v1/device" | "/v1/auths" | "/metrics" | "/-/healthy") => {
                (405, String::new())
            }
            _ => (404, String::new()),
        }
    }

    fn own_metrics(&self) -> String {
        let mut s =
            format!("# TYPE somnus_snmp_info gauge\nsomnus_snmp_info{{version=\"{VERSION}\"}} 1\n");
        for (name, kind, v) in [
            ("devices", "gauge", lock(&self.agents).len() as u64),
            ("requests_sent_total", "counter", snmp::sent()),
            ("reads_total", "counter", self.read.load(Relaxed)),
            ("reads_failed_total", "counter", self.failed.load(Relaxed)),
            ("device_reads_total", "counter", self.asked.load(Relaxed)),
        ] {
            let _ = write!(
                s,
                "# TYPE somnus_snmp_{name} {kind}\nsomnus_snmp_{name} {v}\n"
            );
        }
        s
    }

    fn serve(&self, mut c: TcpStream) -> io::Result<()> {
        c.set_nodelay(true)?;
        c.set_read_timeout(Some(IDLE))?;
        c.set_write_timeout(Some(Duration::from_secs(30)))?;
        let (mut input, mut output, mut b) = (vec![], vec![], [0; 4096]);
        loop {
            match http::parse(&input) {
                Parsed::More => {
                    let n = c.read(&mut b)?;
                    if n == 0 {
                        return Ok(());
                    }
                    input.extend_from_slice(&b[..n]);
                }
                Parsed::Bad(status) => {
                    http::respond(&mut output, status, "", true);
                    return c.write_all(&output);
                }
                Parsed::Whole(r, n) => {
                    input.drain(..n);
                    let (status, body) = self.handle(&r, Some(&c));
                    output.clear();
                    http::respond(&mut output, status, &body, r.close);
                    c.write_all(&output)?;
                    if r.close {
                        return Ok(());
                    }
                }
            }
        }
    }

    fn run(self: &Arc<Self>, listener: &TcpListener) {
        for c in listener.incoming() {
            let Ok(c) = c else {
                // Out of files, most likely: give the others time to end.
                std::thread::sleep(Duration::from_millis(100));
                continue;
            };
            if self.connections.fetch_add(1, Relaxed) >= MAX_CONNECTIONS {
                self.connections.fetch_sub(1, Relaxed);
                continue; // dropped, and so closed
            }
            let server = Arc::clone(self);
            let spawned = std::thread::Builder::new()
                .stack_size(256 << 10)
                .spawn(move || {
                    let _ = server.serve(c);
                    server.connections.fetch_sub(1, Relaxed);
                });
            if spawned.is_err() {
                self.connections.fetch_sub(1, Relaxed);
            }
        }
    }
}

fn main() {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let at = match args
        .iter()
        .map(String::as_str)
        .collect::<Vec<_>>()
        .as_slice()
    {
        ["--version"] => {
            println!("{VERSION}");
            return;
        }
        ["--listen", at] => at.parse::<SocketAddr>().ok(),
        _ => None,
    };
    let Some(at) = at else {
        eprintln!("usage: somnus-snmp --listen 127.0.0.1:PORT | --version");
        std::process::exit(2);
    };
    // Whoever may ask reads any device whose community is known here.
    if !at.ip().is_loopback() {
        eprintln!("somnus-snmp: --listen must be a loopback address");
        std::process::exit(2);
    }
    let now = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default();
    snmp::seed_ids((now.as_nanos() & 0x3fff_ffff) as i32);
    match TcpListener::bind(at) {
        Ok(l) => {
            eprintln!("somnus-snmp {VERSION} listens on {at}");
            Arc::new(Server::default()).run(&l);
        }
        Err(e) => {
            eprintln!("somnus-snmp: listen: {e}");
            std::process::exit(1);
        }
    }
}

#[cfg(test)]
mod tests;
