//! What Somnus wants to know of a switch or firewall beyond the figures
//! Prometheus stores: its interfaces and what is plugged in, neighbours,
//! forwarding and ARP tables, transceivers, parts. In which order a device
//! is asked, what need not be asked again and what each make does its own way
//! is decided here; what it means is Somnus's business.
//!
//! The same rules as in Go (internal/ingest/snmp), request for request, so
//! that either program can read; `internal/ingest/snmp/somnus_test.go` holds them together.

mod bridge;
mod entity;
mod interfaces;
mod json;
mod mib;
mod neighbours;
mod parts;
mod question;
mod report;
mod routes;
mod table;

use std::collections::{BTreeMap, HashMap};
use std::sync::{Arc, OnceLock};
use std::time::Instant;

use crate::ber::{Oid, Value};
use crate::snmp::{self, Error, Session};
use json::object;
pub use question::Question;
use question::{Do, Hardware, PARTS, Part};
use report::{Report, System};
use table::{Section, Status, Table, exists, int, oid, text, whole};

/// Nanoseconds since the program started.
pub fn now() -> i64 {
    static START: OnceLock<Instant> = OnceLock::new();
    START.get_or_init(Instant::now).elapsed().as_nanos() as i64
}

const SECOND: i64 = 1_000_000_000;
const MINUTE: i64 = 60 * SECOND;
/// How long what does not change is not read again.
const HOLD: i64 = 60 * MINUTE;
/// The same for bridge ports and VLANs.
const BRIDGE_HOLD: i64 = 5 * MINUTE;
/// How far the time of the start, worked out from two readings of sysUpTime,
/// may differ within one run of the device.
const BOOT_SKEW: i64 = MINUTE;
/// How many rows one request asks for of tables a switch is slow to answer.
const GENTLE: usize = 10;

/// Whether something read at `at` is still good.
fn held(at: Option<i64>, now: i64, hold: i64) -> bool {
    at.is_some_and(|t| (0..hold).contains(&(now - t)))
}

/// What a device said and does not change between two reads: it is not asked
/// for it again. Every request is answered by the CPU that also answers the
/// pings. Holds while the device keeps its identity, its start and the number
/// of its interfaces.
#[derive(Default)]
pub struct Memo {
    system: Option<System>,
    boot: i64,
    walks: snmp::Memo,
    /// Tables whose values stay, such as the names of interfaces.
    fixed: HashMap<Oid, (i64, Arc<Table>)>,
    /// ifTableLastChange when the names of the interfaces were read.
    interfaces_changed: u64,
    /// The interface the device has in each VLAN.
    svis: BTreeMap<i64, i64>,
    entity: entity::Memo,
    sensors: parts::Sensors,
    parts: parts::Memo,
    bridge: bridge::Memo,
    /// When ipNetToPhysical was found empty although there were ARP entries.
    no_physical_arp: Option<i64>,
}

struct Reader<'a, 'p> {
    s: &'a mut Session<'p>,
    m: &'a mut Memo,
    q: &'a Question,
    r: Report,
    /// When the device said how long it has been up.
    at: i64,
    /// Its ifTableLastChange; 0: it has none.
    changed: u64,
}

/// The answer to a question.
pub fn answer(q: &Question, s: &mut Session, m: &mut Memo) -> String {
    s.space(q.space);
    match q.what {
        Do::Read => read(q, s, m),
        Do::Model => {
            s.memo = std::mem::take(&mut m.walks);
            let out = entity::model(s);
            m.walks = std::mem::take(&mut s.memo);
            out
        }
        Do::Ports => interfaces::states(s),
        Do::Errors => interfaces::errors(s, &q.ports),
        Do::Oper => interfaces::oper(s, &q.ports),
        Do::Links => interfaces::links(s, &q.ports),
        Do::Identity => identity(s),
    }
}

fn read(q: &Question, s: &mut Session, m: &mut Memo) -> String {
    let mut x = Reader {
        s,
        m,
        q,
        r: Report::new(now()),
        at: 0,
        changed: 0,
    };
    if x.system() {
        x.settle();
        x.s.memo = std::mem::take(&mut x.m.walks);
        x.parts();
        x.m.walks = std::mem::take(&mut x.s.memo);
    }
    let usage = x.s.usage;
    x.r.write(now(), usage)
}

impl Reader<'_, '_> {
    /// Who it is and how long it has been up. Without that nothing else counts.
    fn system(&mut self) -> bool {
        let mut names = vec![
            mib::SYS_OBJECT_ID,
            mib::SYS_UP_TIME,
            mib::SYS_NAME,
            mib::SYS_DESCR,
            mib::IF_NUMBER,
        ];
        if self.q.parts.contains(&Part::Interfaces) {
            names.push(mib::IF_TABLE_LAST_CHANGE);
        }
        let names: Vec<Oid> = names.into_iter().map(<[u32]>::to_vec).collect();
        let v = match self.s.get(&names) {
            Ok(v) => v,
            Err(e) => {
                self.r.system_section = Section::failed(e);
                self.r.error = Some(e);
                return false;
            }
        };
        let (Value::Object(id), Value::Ticks(ticks)) = (&v[0], &v[1]) else {
            self.r.system_section = Section {
                parse_errors: 1,
                ..Section::just(Status::ParseError)
            };
            self.r.error = Some(Error::Protocol("no identity"));
            return false;
        };
        self.changed = match v.get(5) {
            Some(Value::Ticks(n) | Value::Unsigned(n) | Value::Counter64(n)) => *n,
            _ => 0,
        };
        self.at = now();
        self.r.system_at = Some(self.at);
        self.r.ticks = *ticks;
        self.r.system = System {
            object_id: id.clone(),
            name: text(Some(&v[2])),
            descr: text(Some(&v[3])),
            interfaces: whole(Some(&v[4]))
                .filter(|n| (0..=1 << 20).contains(n))
                .unwrap_or(-1),
            serial: String::new(),
        };
        self.r.system_section = Section::complete(1);
        true
    }

    /// Forgets everything unless this is the same device, still running.
    fn settle(&mut self) {
        let boot = self.at - self.r.ticks as i64 * (SECOND / 100);
        let same = self.m.system.as_ref() == Some(&self.r.system)
            && (boot - self.m.boot).abs() <= BOOT_SKEW;
        if !same {
            *self.m = Memo {
                walks: snmp::Memo::counting(),
                ..Memo::default()
            };
            self.r.anew = true;
        }
        self.m.system = Some(self.r.system.clone());
        self.m.boot = boot;
    }

    fn made_by(&self, vendor: &[u32]) -> bool {
        self.r.system.object_id.starts_with(vendor)
    }

    fn section(&self, p: Part) -> Section {
        self.r.sections[place(p)].unwrap_or(Section::just(Status::NotRequested))
    }

    fn finish(&mut self, p: Part, s: Section) {
        self.r.sections[place(p)] = Some(s);
    }

    /// No part that failed keeps the next one from being read, unless there
    /// is no time or allowance left.
    fn parts(&mut self) {
        if self.q.serial
            && self.made_by(mib::HILLSTONE)
            && self.s.over().is_none()
            && let Ok(v) = self.s.get(&[mib::HILLSTONE_SERIAL.to_vec()])
        {
            self.r.system.serial = text(v.first());
        }
        for (p, _) in PARTS {
            if !self.q.parts.contains(&p) {
                self.finish(p, Section::just(Status::NotRequested));
            } else if let Some(e) = self.s.over() {
                let s = Section {
                    error: Some(e),
                    ..Section::just(Status::Timeout)
                };
                self.finish(p, s);
            } else if self.s.spent() {
                self.finish(p, Section::failed(Error::Budget));
            } else {
                match p {
                    Part::Interfaces => self.interfaces(),
                    Part::Lag => self.lag(),
                    Part::Entity => self.entity(),
                    Part::Stack => self.stack(),
                    Part::Optics => self.optics(),
                    Part::Lldp => self.lldp(),
                    Part::Cdp => self.cdp(),
                    Part::Fdb => self.fdb(),
                    Part::Arp => self.arp(),
                    Part::Wan => self.wan(),
                }
            }
        }
        // Last, so that nothing waits for it.
        let wanted = self.q.hardware != Hardware::No && self.q.parts.contains(&Part::Entity);
        if wanted && self.s.over().is_none() && !self.s.spent() {
            self.hardware();
        }
    }

    /// The values of these objects, when the device has all of them; None:
    /// it does not, and the section says so.
    fn probe(&mut self, p: Part, names: &[&[u32]]) -> Option<Vec<Value>> {
        let names: Vec<Oid> = names.iter().map(|n| n.to_vec()).collect();
        match self.s.get(&names) {
            Err(e) => self.finish(p, Section::failed(e)),
            Ok(v) if v.iter().all(exists) => return Some(v),
            Ok(_) => self.finish(p, Section::just(Status::Unsupported)),
        }
        None
    }

    /// A table whose values stay: read again after HOLD, and at once when it
    /// has not the rows in use now (`complete`).
    fn fixed(&mut self, cols: &[&[u32]], complete: impl Fn(&Table) -> bool) -> Arc<Table> {
        if let Some((at, t)) = self.m.fixed.get(cols[0])
            && held(Some(*at), now(), HOLD)
            && complete(t)
        {
            return Arc::clone(t);
        }
        self.m.fixed.remove(cols[0]);
        let t = Arc::new(Table::read(self.s, cols, 0));
        if t.status == Status::Complete {
            self.m
                .fixed
                .insert(cols[0].to_vec(), (now(), Arc::clone(&t)));
        }
        t
    }
}

fn place(p: Part) -> usize {
    PARTS.iter().position(|x| x.0 == p).unwrap_or(0)
}

/// One object of a table for each of these rows.
fn instances(col: &[u32], rows: &[i64]) -> Vec<Oid> {
    rows.iter().map(|&i| instance(col, i)).collect()
}

fn instance(col: &[u32], row: i64) -> Oid {
    oid(col, &[row as u32])
}

fn identity(s: &mut Session) -> String {
    let names = [
        mib::SYS_DESCR,
        mib::SYS_OBJECT_ID,
        mib::SYS_NAME,
        mib::SYS_SERVICES,
    ];
    let names: Vec<Oid> = names.iter().map(|n| n.to_vec()).collect();
    let v = s.get(&names);
    object(|o| {
        match &v {
            Ok(v) => {
                o.text("descr", &text(Some(&v[0])));
                o.text("object_id", &text(Some(&v[1])));
                o.text("name", &text(Some(&v[2])));
                o.num("services", whole(Some(&v[3])).unwrap_or(0));
            }
            Err(e) => o.text("error", e.category()),
        }
        usage(o, s);
    })
}

fn usage(o: &mut json::Object, s: &Session) {
    o.object("usage", |o| {
        o.num("requests", s.usage[0]);
        o.num("bytes_sent", s.usage[1]);
        o.num("bytes_received", s.usage[2]);
    });
}

/// A number that a table gives for one of our rows.
fn of(v: &[Value], i: usize) -> Option<i64> {
    int(v.get(i))
}
