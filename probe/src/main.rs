//! somnus-probe asks the devices of a venue whether they answer: ping, TCP
//! port, web service. It decides nothing about them, keeps no history and
//! knows no names; ../README.md says what it does and what it leaves to
//! Somnus.
//!
//! One thread does everything but the service checks, which wait on a
//! connection and so get a thread each, and the trace of a route, which has a
//! socket of its own as well.

mod api;
mod cbc;
mod http;
mod net;
mod ping;
mod service;
mod trace;

use std::collections::HashMap;
use std::fmt::Write as _;
use std::io::{self, Read, Write};
use std::net::{SocketAddr, TcpListener, TcpStream};
use std::os::fd::AsRawFd;
use std::os::unix::net::UnixStream;
use std::sync::mpsc::{Receiver, Sender, channel};
use std::time::Duration;

use api::{Outcome, Question};
use http::Parsed;
use net::{Icmp, Poller, TraceSocket, mono};
use ping::{Done, Miss, Pinger, SECOND};

const VERSION: &str = match option_env!("SOMNUS_VERSION") {
    Some(v) => v,
    None => "dev",
};

const LISTENER: u64 = 0;
const ICMP: u64 = 1;
const WAKE: u64 = 2;
/// Connections have the keys from here on, none twice.
const FIRST: u64 = 16;
const MAX_CONNECTIONS: usize = 1024;
/// Prometheus keeps its connections for five minutes.
const IDLE: i64 = 600 * SECOND;
const MAX_CHECKS: usize = 256;

struct Connection {
    s: TcpStream,
    input: Vec<u8>,
    output: Vec<u8>,
    /// A question of it is open; what else it says waits.
    asked: bool,
    close: bool,
    /// The epoll set has it for writing.
    writing: bool,
    used: i64,
}

/// Who asked: the connection, and whether to close it after the answer.
type Who = (u64, bool);

/// What a thread comes back with.
enum Finished {
    Check(Outcome),
    Trace(io::Result<String>),
}

struct Server {
    poller: Poller,
    listener: TcpListener,
    icmp: Icmp,
    pinger: Pinger<Who>,
    connections: HashMap<u64, Connection>,
    next_key: u64,
    /// Finished service checks and traces, and the socket that wakes us for
    /// them.
    results: Receiver<(Who, Finished)>,
    result: Sender<(Who, Finished)>,
    woken: UnixStream,
    wake: UnixStream,
    running: usize,
    checks: u64,
    /// A trace is on its way: one at a time.
    tracing: bool,
    traces: u64,
}

impl Server {
    fn new(at: SocketAddr) -> io::Result<Self> {
        let told = |what: &'static str| {
            move |e: io::Error| io::Error::new(e.kind(), format!("{what}: {e}"))
        };
        let icmp = Icmp::open().map_err(told("ICMP socket (needs CAP_NET_RAW)"))?;
        let listener = TcpListener::bind(at).map_err(told("listen"))?;
        listener.set_nonblocking(true)?;
        let (woken, wake) = UnixStream::pair()?;
        woken.set_nonblocking(true)?;
        wake.set_nonblocking(true)?;
        let poller = Poller::new()?;
        poller.watch(listener.as_raw_fd(), LISTENER, false)?;
        poller.watch(icmp.as_raw_fd(), ICMP, false)?;
        poller.watch(woken.as_raw_fd(), WAKE, false)?;
        let (result, results) = channel();
        Ok(Self {
            poller,
            listener,
            icmp,
            pinger: Pinger::new(net::random()?),
            connections: HashMap::new(),
            next_key: FIRST,
            results,
            result,
            woken,
            wake,
            running: 0,
            checks: 0,
            tracing: false,
            traces: 0,
        })
    }

    fn run(&mut self) -> io::Result<()> {
        let mut ready = Vec::new();
        let mut done = Vec::new();
        let mut swept = 0;
        loop {
            let now = mono();
            let next = self.pinger.tick(now, &mut self.icmp, &mut done);
            for d in done.drain(..) {
                self.pinged(d);
            }
            if now - swept > 10 * SECOND {
                swept = now;
                self.connections
                    .retain(|_, c| c.asked || now - c.used < IDLE);
            }
            self.poller.wait(next, &mut ready)?;
            for &key in &ready {
                match key {
                    LISTENER => self.accept(),
                    ICMP => {
                        while let Some((packet, at)) = self.icmp.recv() {
                            done.extend(self.pinger.receive(packet, at, mono()));
                        }
                        for d in done.drain(..) {
                            self.pinged(d);
                        }
                    }
                    WAKE => {
                        let _ = self.woken.read(&mut [0; 256]);
                        while let Ok((who, f)) = self.results.try_recv() {
                            self.finished(who, f);
                        }
                    }
                    key => self.serve(key),
                }
            }
        }
    }

    fn accept(&mut self) {
        while let Ok((s, _)) = self.listener.accept() {
            let key = self.next_key;
            if self.connections.len() >= MAX_CONNECTIONS
                || s.set_nonblocking(true).is_err()
                || self.poller.watch(s.as_raw_fd(), key, false).is_err()
            {
                continue; // dropped, and so closed
            }
            let _ = s.set_nodelay(true);
            self.next_key += 1;
            self.connections.insert(
                key,
                Connection {
                    s,
                    input: vec![],
                    output: vec![],
                    asked: false,
                    close: false,
                    writing: false,
                    used: mono(),
                },
            );
        }
    }

    /// Reads what a connection says and does what it asks.
    fn serve(&mut self, key: u64) {
        let Some(c) = self.connections.get_mut(&key) else {
            return;
        };
        c.used = mono();
        let mut b = [0; 4096];
        loop {
            match c.s.read(&mut b) {
                Ok(0) => {
                    self.connections.remove(&key);
                    return;
                }
                Ok(n) => {
                    c.input.extend_from_slice(&b[..n]);
                    if n < b.len() {
                        break;
                    }
                }
                Err(e) if e.kind() == io::ErrorKind::WouldBlock => break,
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(_) => {
                    self.connections.remove(&key);
                    return;
                }
            }
        }
        self.requests(key);
        self.flush(key);
    }

    fn requests(&mut self, key: u64) {
        while let Some(c) = self.connections.get_mut(&key) {
            if c.asked || c.close || c.input.is_empty() {
                return;
            }
            match http::parse(&c.input) {
                Parsed::More => return,
                Parsed::Bad(status) => {
                    http::respond(&mut c.output, status, "", true);
                    c.close = true;
                }
                Parsed::Whole(r, n) => {
                    c.input.drain(..n);
                    c.asked = true;
                    self.handle(key, &r);
                }
            }
        }
    }

    fn handle(&mut self, key: u64, r: &http::Request) {
        let who = (key, r.close);
        let now = mono();
        match (r.method.as_str(), r.path.as_str()) {
            ("GET", "/probe") => match api::question(r) {
                Ok(q) => {
                    let timeout = api::timeout(&q, r.patience);
                    self.ask(who, q, timeout);
                }
                Err(e) => self.answer(who, 400, &(e + "\n")),
            },
            ("POST", "/v1/pings") => match api::list(&r.body) {
                Ok(want) => {
                    self.pinger.list(&want, now);
                    let v = self.pinger.losses(now);
                    self.answer(who, 200, &api::losses(&v));
                }
                Err(e) => self.answer(who, 400, &(e + "\n")),
            },
            ("POST", "/v1/trace") => match api::place(r.param("target")) {
                Ok(_) if self.tracing => self.answer(who, 409, "a trace is running\n"),
                Ok(ip) => self.trace(who, ip),
                Err(e) => self.answer(who, 400, &(e + "\n")),
            },
            ("GET", "/metrics") => {
                let s = self.own_metrics();
                self.answer(who, 200, &s);
            }
            ("GET", "/-/healthy") => self.answer(who, 200, "ok\n"),
            (_, "/probe" | "/v1/pings" | "/v1/trace" | "/metrics" | "/-/healthy") => {
                self.answer(who, 405, "");
            }
            _ => self.answer(who, 404, ""),
        }
    }

    fn ask(&mut self, who: Who, q: Question, timeout: i64) {
        if let Question::Ping(ip) = q {
            self.pinger.ask(ip, timeout, who, mono());
            return;
        }
        self.checks += 1;
        let begun = mono();
        let run = move || {
            let time = Duration::from_nanos(timeout as u64);
            let (ok, status) = match q {
                Question::Ping(_) => unreachable!("asked above"),
                Question::Tcp(at) => (service::tcp(at, time), None),
                Question::Web(w) => {
                    let (ok, code) = service::web(&w, time);
                    (ok, Some(code))
                }
            };
            Outcome {
                ok,
                took: mono() - begun,
                ping: false,
                status,
            }
        };
        if self.running < MAX_CHECKS && self.spawn(who, move || Finished::Check(run())) {
            self.running += 1;
            return;
        }
        // Not asked is not "down": the scrape fails, and nothing is known.
        self.answer(who, 503, "too many checks at once\n");
    }

    /// Does something on a thread of its own, which wakes us with what came
    /// out. False when there is none to be had.
    fn spawn(&self, who: Who, run: impl FnOnce() -> Finished + Send + 'static) -> bool {
        let Ok(mut wake) = self.wake.try_clone() else {
            return false;
        };
        let result = self.result.clone();
        std::thread::Builder::new()
            .stack_size(256 << 10)
            .spawn(move || {
                if result.send((who, run())).is_ok() {
                    let _ = wake.write(&[1]); // full: we are woken already
                }
            })
            .is_ok()
    }

    fn trace(&mut self, who: Who, ip: u32) {
        let run = move || {
            Finished::Trace(TraceSocket::open().and_then(|net| trace::run(ip, net, net::random()?)))
        };
        if self.spawn(who, run) {
            self.tracing = true;
            self.traces += 1;
        } else {
            self.answer(who, 503, "no thread for it\n");
        }
    }

    fn finished(&mut self, who: Who, f: Finished) {
        match f {
            Finished::Check(o) => {
                self.running -= 1;
                self.answer(who, 200, &api::outcome(&o));
            }
            Finished::Trace(t) => {
                self.tracing = false;
                match t {
                    Ok(s) => self.answer(who, 200, &s),
                    Err(e) => self.answer(who, 503, &format!("{e}\n")),
                }
            }
        }
    }

    fn pinged(&mut self, (who, rtt): Done<Who>) {
        if rtt == Err(Miss::Unsent) {
            self.answer(who, 503, "no room to send\n");
            return;
        }
        let o = Outcome {
            ok: rtt.is_ok(),
            took: rtt.unwrap_or(0),
            ping: true,
            status: None,
        };
        self.answer(who, 200, &api::outcome(&o));
    }

    fn answer(&mut self, (key, close): Who, status: u16, body: &str) {
        let Some(c) = self.connections.get_mut(&key) else {
            return; // it hung up meanwhile
        };
        http::respond(&mut c.output, status, body, close);
        c.asked = false;
        c.close |= close;
        c.used = mono();
        self.flush(key);
        // What it said while the question was open.
        if self
            .connections
            .get(&key)
            .is_some_and(|c| !c.input.is_empty())
        {
            self.requests(key);
            self.flush(key);
        }
    }

    fn flush(&mut self, key: u64) {
        let Some(c) = self.connections.get_mut(&key) else {
            return;
        };
        while !c.output.is_empty() {
            match c.s.write(&c.output) {
                Ok(n) => {
                    c.output.drain(..n);
                }
                Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
                Err(e) if e.kind() == io::ErrorKind::WouldBlock => break,
                Err(_) => {
                    self.connections.remove(&key);
                    return;
                }
            }
        }
        let write = !c.output.is_empty();
        if !write && c.close {
            self.connections.remove(&key);
        } else if write != c.writing {
            c.writing = write;
            if self.poller.watch(c.s.as_raw_fd(), key, write).is_err() {
                self.connections.remove(&key);
            }
        }
    }

    fn own_metrics(&self) -> String {
        let mut s = format!(
            "# TYPE somnus_probe_info gauge\nsomnus_probe_info{{version=\"{VERSION}\"}} 1\n"
        );
        for (name, kind, v) in [
            ("listed_addresses", "gauge", self.pinger.listed() as u64),
            ("pings_sent_total", "counter", self.pinger.sent),
            ("pings_answered_total", "counter", self.pinger.answered),
            ("service_checks_total", "counter", self.checks),
            ("traces_total", "counter", self.traces),
        ] {
            let _ = write!(
                s,
                "# TYPE somnus_probe_{name} {kind}\nsomnus_probe_{name} {v}\n"
            );
        }
        s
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
        eprintln!("usage: somnus-probe --listen 127.0.0.1:PORT | --version");
        std::process::exit(2);
    };
    // Whoever may ask can make it knock on any address of the venue.
    if !at.ip().is_loopback() {
        eprintln!("somnus-probe: --listen must be a loopback address");
        std::process::exit(2);
    }
    let e = Server::new(at).and_then(|mut s| {
        eprintln!("somnus-probe {VERSION} listens on {at}");
        s.run()
    });
    if let Err(e) = e {
        eprintln!("somnus-probe: {e}");
        std::process::exit(1);
    }
}
