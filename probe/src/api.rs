//! What is asked and answered, in words (../README.md is the contract; the
//! examples both sides are tested with are in fixtures/probe).

use std::collections::HashMap;
use std::fmt::Write;
use std::net::{Ipv4Addr, SocketAddrV4};

use crate::http::Request;
use crate::ping::{Loss, TIMEOUT};

/// A question about one target.
#[derive(Debug, PartialEq)]
pub enum Question {
    /// Does it answer a ping?
    Ping(u32),
    /// Does the port accept a connection?
    Tcp(SocketAddrV4),
    /// Does the web service answer, and not with an error?
    Web(Web),
}

#[derive(Debug, PartialEq)]
pub struct Web {
    pub at: SocketAddrV4,
    pub tls: bool,
    /// The name it is asked for (Host header, TLS server name).
    pub host: String,
    pub path: String,
}

/// Reads GET /probe, or tells what is wrong with it.
pub fn question(r: &Request) -> Result<Question, String> {
    let target = r.param("target");
    if target.is_empty() {
        return Err("target is missing".into());
    }
    let no = |what: &str| format!("target {target:?} is not {what}");
    let place = |s: &str| {
        s.parse::<SocketAddrV4>()
            .ok()
            .filter(|a| a.port() != 0)
            .ok_or_else(|| no("an IPv4 address and port"))
    };
    match r.param("module") {
        "icmp" => self::place(target).map(Question::Ping),
        "tcp_connect" => place(target).map(Question::Tcp),
        "http_answer" => {
            let (tls, rest) = match target.split_once("://") {
                Some(("http", rest)) => (false, rest),
                Some(("https", rest)) => (true, rest),
                _ => return Err(no("an http or https address")),
            };
            let (at, path) = rest.split_at(rest.find('/').unwrap_or(rest.len()));
            let host = match r.param("hostname") {
                "" => at,
                name => name,
            };
            // Both go into the request as they are.
            if !(host.to_owned() + path)
                .bytes()
                .all(|b| b.is_ascii_graphic())
            {
                return Err(no("printable ASCII"));
            }
            Ok(Question::Web(Web {
                at: place(at)?,
                tls,
                host: host.to_owned(),
                path: if path.is_empty() { "/" } else { path }.to_owned(),
            }))
        }
        other => Err(format!("unknown module {other:?}")),
    }
}

/// The address a trace goes to.
pub fn place(target: &str) -> Result<u32, String> {
    target
        .parse::<Ipv4Addr>()
        .map(Into::into)
        .map_err(|_| format!("target {target:?} is not an IPv4 address"))
}

/// How long a question may take: what its module allows, and half a second
/// less than Prometheus waits, so that a failure is told and not missed.
pub fn timeout(q: &Question, patience: Option<f64>) -> i64 {
    let own = match q {
        Question::Ping(_) => TIMEOUT,
        Question::Tcp(_) | Question::Web(_) => 5 * TIMEOUT,
    };
    match patience.map(|s| ((s - 0.5) * 1e9) as i64) {
        Some(left) if left > 0 => own.min(left),
        _ => own,
    }
}

/// The outcome of a question: how long it took, and whether it succeeded.
#[derive(Clone, Copy, Debug)]
pub struct Outcome {
    pub ok: bool,
    /// Nanoseconds; of a ping its round trip.
    pub took: i64,
    pub ping: bool,
    /// Status code of a web service, 0 without one.
    pub status: Option<u16>,
}

fn seconds(ns: i64) -> f64 {
    ns as f64 / 1e9
}

/// The answer to GET /probe.
pub fn outcome(o: &Outcome) -> String {
    let mut s = format!(
        "# TYPE probe_success gauge\nprobe_success {}\n# TYPE probe_duration_seconds gauge\nprobe_duration_seconds {}\n",
        u8::from(o.ok),
        seconds(o.took)
    );
    if o.ping {
        let rtt = if o.ok { seconds(o.took) } else { 0.0 };
        let _ = write!(
            s,
            "# TYPE probe_icmp_duration_seconds gauge\nprobe_icmp_duration_seconds{{phase=\"rtt\"}} {rtt}\n"
        );
    }
    if let Some(code) = o.status {
        let _ = write!(
            s,
            "# TYPE probe_http_status_code gauge\nprobe_http_status_code {code}\n"
        );
    }
    s
}

/// Reads the list of POST /v1/pings: "ADDRESS MILLISECONDS" to a line. One
/// bad line refuses the whole list.
pub fn list(body: &[u8]) -> Result<HashMap<u32, i64>, String> {
    let mut out = HashMap::new();
    for line in str::from_utf8(body)
        .map_err(|e| e.to_string())?
        .lines()
        .filter(|l| !l.is_empty())
    {
        let mut f = line.split(' ');
        let read = (
            f.next().and_then(|a| a.parse::<Ipv4Addr>().ok()),
            f.next().and_then(|n| n.parse::<u32>().ok()),
        );
        let (Some(a), Some(ms @ 1..)) = read else {
            return Err(format!("bad line {line:?}"));
        };
        out.insert(a.into(), i64::from(ms) * 1_000_000);
    }
    Ok(out)
}

/// The answer to POST /v1/pings: "ADDRESS COVERED LOST RECENT CLEAN ROW MOST"
/// to a line.
pub fn losses(v: &[Loss]) -> String {
    let mut s = String::with_capacity(v.len() * 40);
    for l in v {
        let _ = write!(
            s,
            "{} {} {} ",
            Ipv4Addr::from(l.ip),
            seconds(l.covered),
            seconds(l.lost)
        );
        let _ = match l.recent {
            Some(f) => write!(s, "{f}"),
            None => write!(s, "-"),
        };
        let _ = writeln!(s, " {} {} {}", u8::from(l.clean), l.row, l.most);
    }
    s
}

#[cfg(test)]
mod tests {
    use super::*;

    fn asks(module: &str, target: &str, hostname: &str) -> Request {
        let p = |k: &str, v: &str| (k.to_owned(), v.to_owned());
        Request {
            method: "GET".into(),
            path: "/probe".into(),
            query: vec![
                p("module", module),
                p("target", target),
                p("hostname", hostname),
            ],
            patience: None,
            body: vec![],
            close: false,
        }
    }

    #[test]
    fn questions() {
        let ask = |m: &str, t: &str, h: &str| question(&asks(m, t, h));
        let web = |at: &str, tls, host: &str, path: &str| {
            Ok(Question::Web(Web {
                at: at.parse().unwrap(),
                tls,
                host: host.into(),
                path: path.into(),
            }))
        };
        assert_eq!(ask("icmp", "10.0.0.1", ""), Ok(Question::Ping(0x0a00_0001)));
        assert_eq!(
            ask("tcp_connect", "10.0.0.5:1935", ""),
            Ok(Question::Tcp("10.0.0.5:1935".parse().unwrap()))
        );
        assert_eq!(
            ask("http_answer", "https://10.0.0.6:8443/ok", "live.example"),
            web("10.0.0.6:8443", true, "live.example", "/ok")
        );
        assert_eq!(
            ask("http_answer", "http://10.0.0.6:80", ""),
            web("10.0.0.6:80", false, "10.0.0.6:80", "/")
        );
        for (m, t, h) in [
            ("icmp", "", ""),
            ("icmp", "core.example", ""),
            ("icmp", "::1", ""),
            ("tcp_connect", "10.0.0.5", ""),
            ("tcp_connect", "10.0.0.5:0", ""),
            ("http_answer", "ftp://10.0.0.6:21/", ""),
            ("http_answer", "http://live.example:80/", ""),
            ("http_answer", "http://10.0.0.6:80/a\r\nb: c", ""),
            ("http_answer", "http://10.0.0.6:80/", "a\r\nb: c"),
            ("dns", "10.0.0.1", ""),
            ("", "10.0.0.1", ""),
        ] {
            assert!(ask(m, t, h).is_err(), "{m} {t} {h}");
        }
    }

    #[test]
    fn patience() {
        let ms = |q: &Question, p| timeout(q, p) / 1_000_000;
        let ping = Question::Ping(1);
        let tcp = Question::Tcp("10.0.0.5:1935".parse().unwrap());
        assert_eq!(ms(&ping, None), 1000);
        assert_eq!(ms(&ping, Some(1.8)), 1000);
        assert_eq!(ms(&ping, Some(0.9)), 400);
        assert_eq!(ms(&ping, Some(0.4)), 1000);
        assert_eq!(ms(&tcp, Some(1.8)), 1300);
        assert_eq!(ms(&tcp, None), 5000);
    }

    /// The very bytes the Go side is tested with.
    #[test]
    fn the_shared_examples() {
        let want = include_bytes!("../../fixtures/probe/pings-request.txt");
        let got = list(want).unwrap();
        assert_eq!(got.len(), 3);
        assert_eq!(got[&0x0a0a_010b], 200_000_000);
        assert_eq!(got[&0x0a00_0001], 500_000_000);
        let v = [
            Loss {
                ip: 0x0a00_0001,
                covered: 61_500_000_000,
                lost: 1_500_000_000,
                recent: Some(0.05),
                clean: false,
                row: 2,
                most: 3,
            },
            Loss {
                ip: 0x0a00_0009,
                covered: 0,
                lost: 0,
                recent: None,
                clean: false,
                row: 0,
                most: 0,
            },
            Loss {
                ip: 0x0a0a_010b,
                covered: 3_600_200_000_000,
                lost: 0,
                recent: Some(0.0),
                clean: true,
                row: 0,
                most: 0,
            },
        ];
        assert_eq!(
            losses(&v),
            include_str!("../../fixtures/probe/pings-response.txt")
        );
        let ping = Outcome {
            ok: true,
            took: 1_234_567,
            ping: true,
            status: None,
        };
        assert_eq!(
            outcome(&ping),
            include_str!("../../fixtures/probe/probe-icmp.txt")
        );
        let web = Outcome {
            ok: false,
            took: 25_000_000,
            ping: false,
            status: Some(502),
        };
        assert_eq!(
            outcome(&web),
            include_str!("../../fixtures/probe/probe-http.txt")
        );
    }

    #[test]
    fn bad_lists() {
        assert!(list(b"").unwrap().is_empty());
        for b in [
            &b"10.0.0.1"[..],
            b"10.0.0.1 0",
            b"10.0.0.1 -5",
            b"core 200",
            b"10.0.0.2 200\n10.0.0.1 fast\n",
            b"\xff\xfe 200",
        ] {
            assert!(list(b).is_err(), "{b:?}");
        }
    }
}
