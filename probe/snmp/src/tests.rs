//! The whole program but its listener, against a device made here.

use std::collections::BTreeMap;
use std::net::UdpSocket;
use std::sync::atomic::AtomicBool;

use super::*;
use ber::{Oid, SEQUENCE};

type Mib = BTreeMap<Oid, (u8, Vec<u8>)>;

struct Device {
    mib: Mib,
    /// Requests it does not answer, counted from the first.
    deaf: u64,
    /// Values one answer has room for.
    room: usize,
    asked: AtomicU64,
    broken: AtomicBool,
}

fn oid(s: &str) -> Oid {
    s.split('.').map(|p| p.parse().unwrap()).collect()
}

fn number(tag: u8, v: u64) -> (u8, Vec<u8>) {
    let b = v.to_be_bytes();
    let at = b.iter().position(|&c| c != 0).unwrap_or(7);
    let mut b = b[at..].to_vec();
    if b[0] >= 0x80 {
        b.insert(0, 0);
    }
    (tag, b)
}

impl Device {
    fn answer(&self, q: &[u8]) -> Option<Vec<u8>> {
        let n = self.asked.fetch_add(1, Relaxed);
        if n < self.deaf {
            return None;
        }
        let mut q = q;
        let mut m = ber::take(&mut q)?.1;
        let version = ber::take(&mut m)?.1;
        let community = ber::take(&mut m)?.1;
        let (kind, mut p) = ber::take(&mut m)?;
        let id = ber::take(&mut p)?.1;
        ber::take(&mut p)?;
        let reps = ber::signed(ber::take(&mut p)?.1)?;
        let mut list = ber::take(&mut p)?.1;
        let mut names = vec![];
        while !list.is_empty() {
            let mut one = ber::take(&mut list)?.1;
            names.push(ber::object(ber::take(&mut one)?.1)?);
        }
        let mut vars: Vec<(Oid, (u8, Vec<u8>))> = vec![];
        if kind == ber::GET {
            for o in names {
                let v = self.mib.get(&o).cloned().unwrap_or((0x81, vec![]));
                vars.push((o, v));
            }
        } else {
            for _ in 0..reps {
                for o in &mut names {
                    let next = self
                        .mib
                        .range((
                            std::ops::Bound::Excluded(o.clone()),
                            std::ops::Bound::Unbounded,
                        ))
                        .next();
                    let v = match next {
                        Some((k, v)) => {
                            o.clone_from(k);
                            v.clone()
                        }
                        None => (0x82, vec![]),
                    };
                    vars.push((o.clone(), v));
                }
            }
        }
        let too_big = vars.len() > self.room;
        if too_big {
            vars.clear();
        }
        let mut list = vec![];
        for (o, (tag, v)) in vars {
            let mut one = vec![];
            ber::put_oid(&mut one, &o);
            ber::put(&mut one, tag, &v);
            ber::put(&mut list, SEQUENCE, &one);
        }
        let mut body = vec![];
        ber::put(&mut body, ber::INTEGER, id);
        ber::put_int(&mut body, i32::from(too_big));
        ber::put_int(&mut body, 0);
        ber::put(&mut body, SEQUENCE, &list);
        let mut message = vec![];
        ber::put(&mut message, ber::INTEGER, version);
        ber::put(&mut message, ber::OCTETS, community);
        ber::put(&mut message, ber::RESPONSE, &body);
        let mut out = vec![];
        ber::put(&mut out, SEQUENCE, &message);
        if self.broken.load(Relaxed) {
            out.truncate(out.len() / 2);
        }
        Some(out)
    }
}

/// Starts a device at 127.0.9.LAST.
fn device(last: u8, d: Device) -> (String, Arc<Device>) {
    let at = Ipv4Addr::new(127, 0, 9, last);
    let s = UdpSocket::bind((at, snmp::PORT)).unwrap();
    let d = Arc::new(d);
    let own = Arc::clone(&d);
    std::thread::spawn(move || {
        let mut b = vec![0; 65_535];
        while let Ok((n, from)) = s.recv_from(&mut b) {
            if let Some(a) = own.answer(&b[..n]) {
                let _ = s.send_to(&a, from);
            }
        }
    });
    (at.to_string(), d)
}

fn plain(mib: Mib) -> Device {
    Device {
        mib,
        deaf: 0,
        room: 60,
        asked: AtomicU64::new(0),
        broken: AtomicBool::new(false),
    }
}

/// `ports` ports; every third has no link.
fn ports(ports: u32) -> Mib {
    let mut m = Mib::new();
    for i in 1..=ports {
        let mut set = |col: &str, v: (u8, Vec<u8>)| {
            m.insert(oid(&format!("{col}.{i}")), v);
        };
        set("1.3.6.1.2.1.2.2.1.2", (4, format!("Gi{i}").into_bytes()));
        set("1.3.6.1.2.1.2.2.1.7", number(2, 1));
        set(
            "1.3.6.1.2.1.2.2.1.8",
            number(2, if i % 3 == 0 { 2 } else { 1 }),
        );
        for c in [13, 14, 19, 20] {
            set(
                &format!("1.3.6.1.2.1.2.2.1.{c}"),
                number(0x41, u64::from(i)),
            );
        }
        set(
            "1.3.6.1.2.1.31.1.1.1.1",
            (4, format!("eth{i}").into_bytes()),
        );
        // One more than 2^53, and a little per port.
        for c in [6, 10] {
            set(
                &format!("1.3.6.1.2.1.31.1.1.1.{c}"),
                number(0x46, (1 << 53) + 1000 * u64::from(i)),
            );
        }
        set("1.3.6.1.2.1.31.1.1.1.15", number(0x42, 1000));
        set(
            "1.3.6.1.2.1.31.1.1.1.18",
            (4, b"a \"b\"\\\n\xff\xfe!".to_vec()),
        );
        set("1.3.6.1.2.1.31.1.1.1.19", number(0x43, 0));
    }
    m
}

fn server() -> Server {
    let s = Server::default();
    let r = ask(
        "POST",
        "/v1/auths",
        "",
        b"global public\nws%2Fdefault a%20b%2B%25\n",
    );
    assert_eq!(s.handle(&r, None).0, 200);
    s
}

fn ask(method: &str, path: &str, query: &str, body: &[u8]) -> Request {
    let head = format!(
        "{method} {path}?{query} HTTP/1.1\r\nContent-Length: {}\r\n\r\n",
        body.len()
    );
    match http::parse(&[head.as_bytes(), body].concat()) {
        Parsed::Whole(r, _) => r,
        p => panic!("{p:?}"),
    }
}

fn scrape(s: &Server, to: &str, module: &str) -> (u16, String) {
    let q = format!("auth=ws%2Fdefault&module={module}&target={to}");
    let mut r = ask("GET", "/snmp", &q, b"");
    r.patience = Some(6.5);
    s.handle(&r, None)
}

#[test]
fn ports_of_a_switch() {
    let s = server();
    let (at, d) = device(1, plain(ports(7)));
    let (status, page) = scrape(&s, &at, "switch_port");
    assert_eq!(status, 200, "{page}");
    assert!(page.contains("# TYPE ifOperStatus gauge\nifOperStatus{ifIndex=\"1\"} 1\n"));
    assert!(page.contains("ifOperStatus{ifIndex=\"3\"} 2\n"));
    // Wrapped at 2^53, as the SNMP Exporter does.
    assert!(page.contains("# TYPE ifHCInOctets counter\nifHCInOctets{ifIndex=\"1\"} 1000\n"));
    // Without link only the two states are read.
    assert_eq!(page.matches("ifIndex=\"3\"").count(), 2);
    assert_eq!(page.matches("ifIndex=\"4\"").count(), 10);
    // Its size is known now: fewer requests, the same answer.
    let first = d.asked.swap(0, Relaxed);
    assert_eq!(scrape(&s, &at, "switch_port"), (200, page));
    assert!(d.asked.load(Relaxed) < first);
}

#[test]
fn interfaces_of_a_firewall() {
    let s = server();
    let (at, _) = device(2, plain(ports(5)));
    let (_, one_by_one) = scrape(&s, &at, "if_mib");
    let l = "ifHCOutOctets{ifIndex=\"5\",ifAlias=\"a \\\"b\\\"\\\\\\n\u{fffd}!\",ifDescr=\"Gi5\",ifName=\"eth5\"} 5000\n";
    assert!(one_by_one.contains(l), "{one_by_one}");
    assert_eq!(scrape(&s, &at, "if_mib"), (200, one_by_one));
}

#[test]
fn a_device_with_little_room() {
    let s = server();
    let (at, _) = device(
        3,
        Device {
            room: 7,
            ..plain(ports(20))
        },
    );
    let (roomy, _) = device(4, plain(ports(20)));
    for _ in 0..2 {
        assert_eq!(
            scrape(&s, &at, "switch_port"),
            scrape(&s, &roomy, "switch_port")
        );
    }
}

#[test]
fn a_lost_packet_and_a_broken_answer() {
    let s = server();
    let (at, d) = device(
        5,
        Device {
            deaf: 1,
            ..plain(ports(3))
        },
    );
    assert_eq!(scrape(&s, &at, "switch_port").0, 200);
    d.broken.store(true, Relaxed);
    let (status, why) = scrape(&s, &at, "switch_port");
    assert_eq!((status, why.as_str()), (500, "snmp timeout: no response\n"));
    d.broken.store(false, Relaxed);
    assert_eq!(scrape(&s, &at, "switch_port").0, 200);
    assert_eq!(lock(&s.agents).len(), 1);
}

#[test]
fn scalars_and_what_a_device_does_not_have() {
    let s = server();
    let mut m = Mib::new();
    m.insert(oid("1.3.6.1.2.1.1.3.0"), number(0x43, 4711));
    m.insert(oid("1.3.6.1.2.1.1.5.0"), (4, b"sw-1".to_vec()));
    let (at, _) = device(6, plain(m));
    let want = "# TYPE sysUpTime gauge\nsysUpTime 4711\n# TYPE sysName gauge\nsysName{sysName=\"sw-1\"} 1\n";
    assert_eq!(scrape(&s, &at, "system_uptime"), (200, want.into()));
    // An empty answer is not a zero.
    assert_eq!(scrape(&s, &at, "hillstone_ha"), (200, String::new()));
    assert_eq!(scrape(&s, &at, "cisco_resources"), (200, String::new()));
}

#[test]
fn a_firebox_and_other_firewalls() {
    let s = server();
    let mut m = Mib::new();
    m.insert(oid("1.3.6.1.2.1.1.3.0"), number(0x43, 4711));
    m.insert(oid("1.3.6.1.4.1.3097.6.3.77.0"), number(0x46, 1234));
    m.insert(oid("1.3.6.1.4.1.2021.4.5.0"), number(2, 3_900_000));
    m.insert(oid("1.3.6.1.4.1.2021.4.27.0"), number(0x46, 2_100_000));
    m.insert(oid("1.3.6.1.4.1.3097.6.6.1.0"), number(2, 1));
    m.insert(oid("1.3.6.1.4.1.3097.6.6.2.0"), (4, b"SYN-A".to_vec()));
    m.insert(oid("1.3.6.1.4.1.3097.6.6.3.0"), number(2, 3));
    let (at, d) = device(8, plain(m));
    let (status, page) = scrape(&s, &at, "watchguard");
    assert_eq!(status, 200, "{page}");
    for l in [
        "sysUpTime 4711",
        "wgSystemCpuUtil1 1234",
        "memTotalReal 3900000",
        "memSysAvail 2100000",
        "wgClusterEnabled 1",
        "wgFirstMemberId{wgFirstMemberId=\"SYN-A\"} 1",
        "wgFirstMemberRole 3",
    ] {
        assert!(page.contains(&format!("\n{l}\n")), "{l} not in {page}");
    }
    // What it does not have is not there, and not zero.
    assert!(!page.contains("memBuffer") && !page.contains("wgSecondMember"));
    assert_eq!(d.asked.load(Relaxed), 1, "one request for all of it");
    // Another make has none of it.
    let mut m = Mib::new();
    m.insert(oid("1.3.6.1.2.1.1.3.0"), number(0x43, 4711));
    let (at, _) = device(10, plain(m));
    let want = "# TYPE sysUpTime gauge\nsysUpTime 4711\n";
    assert_eq!(scrape(&s, &at, "watchguard"), (200, want.into()));
}

#[test]
fn questions_it_cannot_answer() {
    let s = server();
    for (path, query, want) in [
        ("/snmp", "auth=global&module=nonsense&target=127.0.9.1", 400),
        ("/snmp", "auth=global&module=switch_port&target=name", 400),
        (
            "/snmp",
            "auth=other&module=switch_port&target=127.0.9.1",
            503,
        ),
        ("/v1/auths", "", 405),
        ("/config", "", 404),
    ] {
        assert_eq!(
            s.handle(&ask("GET", path, query, b""), None).0,
            want,
            "{path} {query}"
        );
    }
    for bad in [
        &b"name\n"[..],
        b"name \n",
        b" x\n",
        b"name %zz\n",
        b"\xff x\n",
    ] {
        assert_eq!(
            s.handle(&ask("POST", "/v1/auths", "", bad), None).0,
            400,
            "{bad:?}"
        );
    }
    // What it was told before still holds, and is not told to anybody.
    assert_eq!(s.community("ws/default", Instant::now()).unwrap(), "a b+%");
    assert!(!s.own_metrics().contains("public"));
}

#[test]
fn it_waits_to_be_told_the_communities() {
    let s = Arc::new(Server::default());
    let (at, _) = device(7, plain(ports(1)));
    let asked = {
        let s = Arc::clone(&s);
        std::thread::spawn(move || scrape(&s, &at, "switch_port").0)
    };
    std::thread::sleep(Duration::from_millis(200));
    s.handle(&ask("POST", "/v1/auths", "", b"ws%2Fdefault x\n"), None);
    assert_eq!(asked.join().unwrap(), 200);
    // Nobody tells: it says so before Prometheus gives up.
    let mut r = ask(
        "GET",
        "/snmp",
        "auth=x&module=switch_port&target=127.0.9.7",
        b"",
    );
    r.patience = Some(0.7);
    assert_eq!(Server::default().handle(&r, None).0, 503);
}

#[test]
fn a_read_that_goes_wrong_leaves_the_device_free() {
    let a = Agent::new();
    let end = Instant::now() + Duration::from_millis(50);
    let ended = catch_unwind(AssertUnwindSafe(|| {
        let _turn = a.turn(end).unwrap();
        assert!(a.turn(end).is_none(), "two at a time");
        panic!("on purpose");
    }));
    assert!(ended.is_err());
    assert!(a.turn(end).is_some());
}
