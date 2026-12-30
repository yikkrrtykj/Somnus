//! Interfaces and aggregates; what a port does right now.

use std::collections::{BTreeMap, BTreeSet, HashSet};

use super::json::object;
use super::question::Part;
use super::report::Interface;
use super::table::{Cell, Section, Status, Table, cell, int, oid, single, text, whole};
use super::{Reader, instance, instances, mib, of, usage};
use crate::ber::Oid;
use crate::snmp::Session;

const MAX_NAME: usize = 128;
/// Bounds the read of the states of all ports.
const MAX_STATES: usize = 1024;

/// The VLAN of the interface a layer 3 switch has in it, from its name:
/// Vlan100, Vl100, Vlanif100, Vlan-interface100.
fn vlan_of(name: &str) -> Option<i64> {
    let n = name.to_ascii_lowercase();
    let rest = n.strip_prefix("vl")?;
    let rest = rest.strip_prefix("an").unwrap_or(rest);
    let digits = rest
        .strip_prefix("-interface")
        .or_else(|| rest.strip_prefix("if"))
        .unwrap_or(rest);
    ((1..=4).contains(&digits.len()) && digits.bytes().all(|c| c.is_ascii_digit()))
        .then(|| digits.parse().ok())?
}

/// identity.ClassifyPort: an aggregate by its type, or its name.
fn is_aggregate(kind: i64, name: &str) -> bool {
    let n: String = name.to_lowercase().split_whitespace().collect();
    let then_digit = |p: &str| {
        n.strip_prefix(p)
            .is_some_and(|r| r.starts_with(|c: char| c.is_ascii_digit()))
    };
    kind == 161 || n.starts_with("port-channel") || then_digit("po") || then_digit("ae")
}

/// Which aggregate each port belongs to, by everything that says so.
#[derive(Default)]
struct Parents {
    aggregates: HashSet<i64>,
    of: BTreeMap<i64, BTreeSet<i64>>,
}

impl Parents {
    fn add(&mut self, port: i64, parent: i64) {
        if parent > 0 && parent != port && self.aggregates.contains(&parent) {
            self.of.entry(port).or_default().insert(parent);
        }
    }
}

impl Reader<'_, '_> {
    pub(super) fn interfaces(&mut self) {
        if self.r.system.interfaces < 0 {
            return self.finish(Part::Interfaces, Section::just(Status::Unsupported));
        }
        // What changes on an interface, and what stays.
        let moving = [mib::IF_ADMIN_STATUS, mib::IF_OPER_STATUS, mib::IF_ALIAS];
        let staying = [mib::IF_DESCR, mib::IF_TYPE, mib::IF_NAME];
        let mut t = Table::read(self.s, &moving, 0);
        if t.error.is_none() {
            let v = std::mem::replace(&mut self.m.interfaces_changed, self.changed);
            let same = v == self.changed;
            let names = self.fixed(&staying, |old| same && old.same_rows(&t));
            t.status = t.status.worst(names.status);
            t.error = names.error;
            for row in t.rows.values_mut() {
                row.resize(6, None);
            }
            for (i, row) in &names.rows {
                let to = t.rows.entry(i.clone()).or_insert_with(|| vec![None; 6]);
                to[3..].clone_from_slice(row);
            }
        }
        let mut bad = 0;
        self.m.svis.clear();
        for (i, row) in &t.rows {
            let Some(x) = single(i).and_then(|i| interface(i, row)) else {
                bad += 1;
                continue;
            };
            if let Some(v) = vlan_of(&x.name) {
                self.m.svis.insert(v, x.index);
            }
            self.r.interfaces.push(x);
        }
        self.finish(Part::Interfaces, t.section(self.r.interfaces.len(), bad));
    }

    /// The aggregate of each port, from the tables of LACP, `PAgP` and the
    /// interface stack. A port that they place in different ones gets none.
    /// A member that is down is attached to nothing there; its LACP key,
    /// which is configured, still names its aggregate.
    pub(super) fn lag(&mut self) {
        let mut p = Parents::default();
        for x in &self.r.interfaces {
            if is_aggregate(x.kind, &x.name) {
                p.aggregates.insert(x.index);
            }
        }
        let t = Table::read(self.s, &[mib::LAG_ATTACHED, mib::PAGP_GROUP], 0);
        let keys = Table::read(self.s, &[mib::LAG_KEY, mib::LAG_PORT_KEY], 0);
        let stack = Table::read(self.s, &[mib::IF_STACK_STATUS], 0);
        let (mut status, mut error) = (t.status, t.error);
        if !stack.status.usable() {
            status = status.worst(stack.status);
            error = error.or(stack.error);
        }
        let mut bad = 0;
        for (i, row) in &t.rows {
            let Some(port) = single(i) else {
                bad += 1;
                continue;
            };
            for c in [0, 1] {
                p.add(port, int(cell(row, c)).unwrap_or(0));
            }
        }
        for (i, row) in &stack.rows {
            let [higher, lower] = i[..] else {
                bad += 1;
                continue;
            };
            if int(cell(row, 0)) == Some(1) {
                p.add(lower.into(), higher.into());
            }
        }
        // Only a key that one aggregate alone has counts, and only for a
        // port that nothing else places.
        let mut of_key: BTreeMap<i64, i64> = BTreeMap::new();
        let mut of_port = vec![];
        for (i, row) in &keys.rows {
            let Some(i) = single(i) else { continue };
            if let Some(k) = int(cell(row, 0)).filter(|&k| k > 0)
                && p.aggregates.contains(&i)
            {
                of_key.entry(k).and_modify(|a| *a = -1).or_insert(i);
            }
            if let Some(k) = int(cell(row, 1)).filter(|&k| k > 0) {
                of_port.push((i, k));
            }
        }
        for (port, k) in of_port {
            if !p.aggregates.contains(&port) && !p.of.contains_key(&port) {
                p.add(port, of_key.get(&k).copied().unwrap_or(0));
            }
        }
        let mut resolved = 0;
        for x in &mut self.r.interfaces {
            let Some(all) = p.of.get(&x.index) else {
                continue;
            };
            if all.len() == 1 {
                x.parent = all.iter().copied().next().unwrap_or(0);
                resolved += 1;
            } else {
                bad += 1;
            }
        }
        self.finish(Part::Lag, Section::of(status, error, resolved, bad));
    }
}

fn interface(index: i64, row: &[Cell]) -> Option<Interface> {
    let descr = text(cell(row, 3));
    let mut name = text(cell(row, 5));
    if name.is_empty() {
        name.clone_from(&descr);
    }
    (1..=MAX_NAME).contains(&name.len()).then(|| Interface {
        index,
        name,
        descr,
        alias: text(cell(row, 2)),
        kind: int(cell(row, 4)).unwrap_or(0),
        admin: int(cell(row, 0)).unwrap_or(0),
        oper: int(cell(row, 1)).unwrap_or(0),
        parent: 0,
    })
}

/// ifOperStatus of every port by its name; only a complete read is given.
pub fn states(s: &mut Session) -> String {
    let cols = [mib::IF_OPER_STATUS, mib::IF_NAME, mib::IF_DESCR];
    let t = Table::read(s, &cols, MAX_STATES);
    let mut all = vec![];
    if t.status == Status::Complete {
        for (i, row) in &t.rows {
            let name = [1, 2]
                .map(|c| text(cell(row, c)))
                .into_iter()
                .find(|n| !n.is_empty());
            if let (Some(_), Some(name), Some(st)) = (single(i), name, int(cell(row, 0)))
                && name.len() <= MAX_NAME
            {
                all.push((name, st));
            }
        }
    }
    object(|o| {
        o.list("ports", &all, |o, x| {
            o.text("name", &x.0);
            o.num("status", x.1);
        });
        if t.status != Status::Complete {
            o.text("error", t.error.map_or("incomplete", |e| e.category()));
        }
        usage(o, s);
    })
}

/// `EtherLike-MIB`: why a packet counted as an error.
const KINDS: [(&str, u32); 9] = [
    ("alignment", 2),
    ("fcs", 3),
    ("late", 8),
    ("excessive", 9),
    ("internal_tx", 10),
    ("carrier", 11),
    ("too_long", 13),
    ("internal_rx", 16),
    ("symbol", 18),
];

/// The error counters of a few ports, one small request for each.
pub fn errors(s: &mut Session, ports: &[i64]) -> String {
    let mut all = vec![];
    let mut error = None;
    for &p in ports {
        let mut names = vec![
            instance(mib::IF_IN_ERRORS, p),
            instance(mib::IF_OUT_ERRORS, p),
        ];
        names.extend(KINDS.iter().map(|k| oid(mib::DOT3_STATS, &[k.1, p as u32])));
        let v = match s.get(&names) {
            Ok(v) => v,
            Err(e) => {
                error = Some(e);
                break;
            }
        };
        let n: Vec<Option<i64>> = v
            .iter()
            .map(|v| whole(Some(v)).filter(|&n| n >= 0))
            .collect();
        if n[0].is_some() {
            all.push((p, n));
        }
    }
    object(|o| {
        o.list("ports", &all, |o, (p, n)| {
            o.num("if_index", p);
            o.num("in", n[0].unwrap_or(0));
            o.num("out", n[1].unwrap_or(0));
            o.object("kinds", |o| {
                for (k, n) in KINDS.iter().zip(&n[2..]) {
                    if let Some(n) = n {
                        o.num(k.0, n);
                    }
                }
            });
        });
        o.text("error", error.map_or("", |e| e.category()));
        usage(o, s);
    })
}

/// Whether these ports are up. One the device says nothing of is left out.
pub fn oper(s: &mut Session, ports: &[i64]) -> String {
    let v = s
        .get_some(&instances(mib::IF_OPER_STATUS, ports))
        .unwrap_or_else(|(some, _)| some);
    let all: Vec<(i64, i64)> = ports
        .iter()
        .zip(&v)
        .filter_map(|(&p, v)| Some((p, whole(Some(v)).filter(|n| (1..=7).contains(n))?)))
        .collect();
    object(|o| {
        o.list("ports", &all, |o, x| {
            o.num("if_index", x.0);
            o.num("status", x.1);
        });
        usage(o, s);
    })
}

/// The speed and duplex these ports negotiated.
pub fn links(s: &mut Session, ports: &[i64]) -> String {
    let names: Vec<Oid> = ports
        .iter()
        .flat_map(|&p| {
            [
                instance(mib::IF_HIGH_SPEED, p),
                instance(mib::DOT3_DUPLEX, p),
            ]
        })
        .collect();
    let v = s.get_some(&names).unwrap_or_else(|(some, _)| some);
    let all: Vec<(i64, i64, bool)> = ports
        .iter()
        .enumerate()
        .take(v.len().div_ceil(2))
        .map(|(i, &p)| {
            let speed = of(&v, 2 * i).filter(|n| (1..=1_000_000).contains(n));
            (p, speed.unwrap_or(0), of(&v, 2 * i + 1) == Some(2))
        })
        .collect();
    object(|o| {
        o.list("ports", &all, |o, x| {
            o.num("if_index", x.0);
            o.num("speed_mbps", x.1);
            o.flag("half_duplex", x.2);
        });
        usage(o, s);
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn names_that_say_what_a_port_is() {
        for (name, want) in [
            ("Vlan100", Some(100)),
            ("vl7", Some(7)),
            ("Vlanif100", Some(100)),
            ("Vlan-interface4094", Some(4094)),
            ("Vlif12", Some(12)),
            ("Vlan", None),
            ("Vlan12345", None),
            ("Vlan1.2", None),
            ("Gi1/0/1", None),
        ] {
            assert_eq!(vlan_of(name), want, "{name}");
        }
        for (kind, name, want) in [
            (161, "x", true),
            (6, "Po1", true),
            (6, "Port-channel 12", true),
            (6, "ae0", true),
            (6, "aex", false),
            (6, "port1", false),
            (6, "Gi1/0/1", false),
        ] {
            assert_eq!(is_aggregate(kind, name), want, "{name}");
        }
    }
}
