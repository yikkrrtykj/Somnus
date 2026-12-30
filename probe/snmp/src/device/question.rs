//! What Somnus asks: a line for each thing, "KEY VALUE", lists with commas,
//! text percent-encoded.

use std::net::{IpAddr, SocketAddr};
use std::time::Duration;

use super::table::Mac;
use crate::http::unescape;
use crate::snmp::{Limits, PORT};

#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Do {
    /// Everything in `parts`.
    Read,
    /// The columns of ENTITY-MIB that name the model.
    Model,
    /// The state of every port, by name.
    Ports,
    /// The error counters of `ports`.
    Errors,
    /// Whether `ports` are up.
    Oper,
    /// What `ports` negotiated.
    Links,
    /// What tells one kind of device from another.
    Identity,
}

/// Whether temperatures, fans, supplies and `PoE` are read.
#[derive(Clone, Copy, PartialEq, Debug, Default)]
pub enum Hardware {
    #[default]
    No,
    /// When it is time for them again.
    Due,
    Now,
}

#[derive(Clone, Copy, PartialEq, Debug)]
pub enum Part {
    Interfaces,
    Lag,
    Entity,
    Stack,
    Optics,
    Lldp,
    Cdp,
    Fdb,
    Arp,
    Wan,
}

/// In the order they are read.
pub const PARTS: [(Part, &str); 10] = [
    (Part::Interfaces, "ifmib"),
    (Part::Lag, "lag"),
    (Part::Entity, "entity"),
    (Part::Stack, "stackwise"),
    (Part::Optics, "optics"),
    (Part::Lldp, "lldp"),
    (Part::Cdp, "cdp"),
    (Part::Fdb, "fdb"),
    (Part::Arp, "arp"),
    (Part::Wan, "wan"),
];

pub struct Question {
    pub what: Do,
    pub to: SocketAddr,
    pub community: String,
    /// Under which name what was learnt of the device is kept; "": it is not.
    pub memo: String,
    pub parts: Vec<Part>,
    /// How long whoever asks waits.
    pub patience: Duration,
    /// How long the read may rest between its requests.
    pub space: Duration,
    pub limits: Limits,
    /// Most rows of the forwarding table, the neighbours, the ARP table; 0:
    /// what the limits say.
    pub fdb_rows: usize,
    pub neighbours: usize,
    pub arp_rows: usize,
    pub hardware: Hardware,
    /// Also the serial of a firewall that has it in an object of its own.
    pub serial: bool,
    /// ifIndexes of the seat ports, and the VLANs of the players.
    pub seats: Vec<i64>,
    pub vlans: Vec<i64>,
    /// The access points, and the VLANs they may be in.
    pub aps: Vec<Mac>,
    pub ap_vlans: Vec<i64>,
    /// Only the ARP entries of the interfaces in these VLANs.
    pub arp_vlans: Vec<i64>,
    /// ifIndexes for `Errors`, `Oper` and `Links`.
    pub ports: Vec<i64>,
}

fn list<T>(s: &str, one: impl Fn(&str) -> Option<T>) -> Option<Vec<T>> {
    s.split(',').filter(|x| !x.is_empty()).map(one).collect()
}

fn mac(s: &str) -> Option<Mac> {
    let mut out = Mac::default();
    let mut parts = s.split(':');
    for b in &mut out {
        *b = u8::from_str_radix(parts.next()?, 16).ok()?;
    }
    parts.next().is_none().then_some(out)
}

fn index(s: &str) -> Option<i64> {
    s.parse().ok().filter(|n| (1..=1 << 31).contains(n))
}

impl Question {
    pub fn parse(body: &[u8]) -> Option<Self> {
        let mut q = Self {
            what: Do::Read,
            to: SocketAddr::from(([0, 0, 0, 0], PORT)),
            community: String::new(),
            memo: String::new(),
            parts: vec![],
            patience: Duration::ZERO,
            space: Duration::ZERO,
            limits: Limits {
                objects: 16,
                ..Limits::default()
            },
            fdb_rows: 0,
            neighbours: 0,
            arp_rows: 0,
            hardware: Hardware::No,
            serial: false,
            seats: vec![],
            vlans: vec![],
            aps: vec![],
            ap_vlans: vec![],
            arp_vlans: vec![],
            ports: vec![],
        };
        for line in str::from_utf8(body).ok()?.lines() {
            let (key, v) = line.split_once(' ')?;
            let number = || v.parse::<u32>().ok();
            let count = || number().map(|n| n as usize);
            let millis = || number().map(|n| Duration::from_millis(n.into()));
            match key {
                "do" => {
                    q.what = match v {
                        "read" => Do::Read,
                        "model" => Do::Model,
                        "ports" => Do::Ports,
                        "errors" => Do::Errors,
                        "oper" => Do::Oper,
                        "links" => Do::Links,
                        "identity" => Do::Identity,
                        _ => return None,
                    }
                }
                "address" => q.to.set_ip(v.parse::<IpAddr>().ok()?),
                "port" => q.to.set_port(v.parse().ok()?),
                "community" => q.community = unescape(v)?,
                "memo" => q.memo = unescape(v)?,
                "parts" => {
                    q.parts = list(v, |x| PARTS.iter().find(|p| p.1 == x).map(|p| p.0))?;
                }
                "patience" => q.patience = millis()?,
                "space" => q.space = millis()?,
                "timeout" => q.limits.timeout = millis()?,
                "tries" => q.limits.tries = count()?,
                "repetitions" => q.limits.repetitions = count()?,
                "objects" => q.limits.objects = count()?,
                "rows" => q.limits.rows = count()?,
                "steps" => q.limits.steps = count()?,
                "requests" => q.limits.requests = number()?.into(),
                "bytes" => q.limits.bytes = number()?.into(),
                "fdb_rows" => q.fdb_rows = count()?,
                "neighbours" => q.neighbours = count()?,
                "arp_rows" => q.arp_rows = count()?,
                "hardware" => {
                    q.hardware = match v {
                        "due" => Hardware::Due,
                        "now" => Hardware::Now,
                        _ => return None,
                    }
                }
                "serial" => q.serial = v == "yes",
                "seats" => q.seats = list(v, index)?,
                "vlans" => q.vlans = list(v, index)?,
                // One that is no MAC is not looked for.
                "aps" => q.aps = v.split(',').filter_map(mac).collect(),
                "ap_vlans" => q.ap_vlans = list(v, index)?,
                "arp_vlans" => q.arp_vlans = list(v, index)?,
                "ports" => q.ports = list(v, index)?,
                // Not understood: better no answer than another one.
                _ => return None,
            }
        }
        let l = &q.limits;
        let sane = (1..=255).contains(&q.community.len())
            && !q.to.ip().is_unspecified()
            && !q.to.ip().is_multicast()
            && q.to.port() != 0
            && (1..=600_000).contains(&q.patience.as_millis())
            && (1..=30_000).contains(&l.timeout.as_millis())
            && (1..=4).contains(&l.tries)
            && (1..=100).contains(&l.repetitions)
            && (1..=60).contains(&l.objects)
            && (1..=200_000).contains(&l.rows)
            && (1..=20_000).contains(&l.steps);
        sane.then_some(q)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_question() {
        let q = Question::parse(
            b"do read\naddress 192.0.2.10\nport 1161\ncommunity a%20b%2B\nmemo ws%2F1\nparts ifmib,fdb\npatience 25000\nspace 2500\ntimeout 2000\nhardware due\nserial yes\nseats 10101,10102\naps 02:00:00:00:00:0a,x,02:00\n",
        )
        .unwrap();
        assert_eq!(q.to, "192.0.2.10:1161".parse().unwrap());
        assert_eq!((q.community.as_str(), q.memo.as_str()), ("a b+", "ws/1"));
        assert_eq!(q.parts, [Part::Interfaces, Part::Fdb]);
        assert_eq!((q.hardware, q.serial), (Hardware::Due, true));
        assert_eq!(q.seats, [10101, 10102]);
        assert_eq!(q.aps, [[2, 0, 0, 0, 0, 10]]);
    }

    #[test]
    fn what_is_no_question() {
        let good = "address 192.0.2.10\ncommunity x\npatience 1000\n";
        assert!(Question::parse(good.as_bytes()).is_some());
        for bad in [
            "address 192.0.2.10\npatience 1000\n",
            "address 192.0.2.10\ncommunity x\n",
            "community x\npatience 1000\n",
            &format!("{good}address 224.0.0.1\n"),
            &format!("{good}parts ifmib,nonsense\n"),
            &format!("{good}tries 0\n"),
            &format!("{good}surprise 1\n"),
            &format!("{good}seats 0\n"),
        ] {
            assert!(Question::parse(bad.as_bytes()).is_none(), "{bad}");
        }
    }
}
