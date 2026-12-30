//! What is read of a device, and how it is told to Prometheus: metric names,
//! types and labels are those of the SNMP Exporter, so that the stored
//! history goes on.

use std::collections::BTreeMap;
use std::fmt::Write;

use crate::ber::{Oid, Value};
use crate::snmp::{Error, Session};

#[derive(Clone, Copy, PartialEq)]
enum Kind {
    Gauge,
    Counter,
    Text,
}
use Kind::{Counter, Gauge, Text};

type Metric = (&'static str, Kind, &'static str);

#[derive(Default)]
pub struct Module {
    /// Scalars.
    get: &'static [Metric],
    /// Columns of a table.
    walk: &'static [Metric],
    /// Columns read only of the rows whose ifOperStatus (walk[1]) is up.
    of_up: &'static [Metric],
    /// Labels of every row, read with the table.
    names: &'static [Metric],
    index: &'static str,
}

const STATUS: [Metric; 2] = [
    ("ifAdminStatus", Gauge, "1.3.6.1.2.1.2.2.1.7"),
    ("ifOperStatus", Gauge, "1.3.6.1.2.1.2.2.1.8"),
];
const COUNTERS: [Metric; 8] = [
    ("ifInDiscards", Counter, "1.3.6.1.2.1.2.2.1.13"),
    ("ifInErrors", Counter, "1.3.6.1.2.1.2.2.1.14"),
    ("ifOutDiscards", Counter, "1.3.6.1.2.1.2.2.1.19"),
    ("ifOutErrors", Counter, "1.3.6.1.2.1.2.2.1.20"),
    ("ifHCInOctets", Counter, "1.3.6.1.2.1.31.1.1.1.6"),
    ("ifHCOutOctets", Counter, "1.3.6.1.2.1.31.1.1.1.10"),
    ("ifHighSpeed", Gauge, "1.3.6.1.2.1.31.1.1.1.15"),
    (
        "ifCounterDiscontinuityTime",
        Gauge,
        "1.3.6.1.2.1.31.1.1.1.19",
    ),
];

const fn all() -> [Metric; 10] {
    let (s, c) = (STATUS, COUNTERS);
    [s[0], s[1], c[0], c[1], c[2], c[3], c[4], c[5], c[6], c[7]]
}
static ALL: [Metric; 10] = all();

/// The parts of the module of this name; none if there is no such module.
pub fn parts(name: &str) -> Vec<Module> {
    match name {
        "system_uptime" => vec![Module {
            get: &[
                ("sysUpTime", Gauge, "1.3.6.1.2.1.1.3.0"),
                ("sysName", Text, "1.3.6.1.2.1.1.5.0"),
            ],
            ..Module::default()
        }],
        "hillstone_ha" => vec![Module {
            get: &[
                ("sysCPU", Gauge, "1.3.6.1.4.1.28557.2.2.1.3.0"),
                ("sysTotalMemory", Gauge, "1.3.6.1.4.1.28557.2.2.1.4.0"),
                ("sysCurMemory", Gauge, "1.3.6.1.4.1.28557.2.2.1.5.0"),
                ("sysHAStatus", Gauge, "1.3.6.1.4.1.28557.2.2.1.8.0"),
            ],
            ..Module::default()
        }],
        "watchguard" => vec![Module {
            get: &[
                ("sysUpTime", Gauge, "1.3.6.1.2.1.1.3.0"),
                ("wgSystemCpuUtil1", Gauge, "1.3.6.1.4.1.3097.6.3.77.0"),
                ("memTotalReal", Gauge, "1.3.6.1.4.1.2021.4.5.0"),
                ("memAvailReal", Gauge, "1.3.6.1.4.1.2021.4.6.0"),
                ("memBuffer", Gauge, "1.3.6.1.4.1.2021.4.14.0"),
                ("memCached", Gauge, "1.3.6.1.4.1.2021.4.15.0"),
                ("memSysAvail", Gauge, "1.3.6.1.4.1.2021.4.27.0"),
                ("wgClusterEnabled", Gauge, "1.3.6.1.4.1.3097.6.6.1.0"),
                ("wgFirstMemberId", Text, "1.3.6.1.4.1.3097.6.6.2.0"),
                ("wgFirstMemberRole", Gauge, "1.3.6.1.4.1.3097.6.6.3.0"),
                ("wgSecondMemberId", Text, "1.3.6.1.4.1.3097.6.6.8.0"),
                ("wgSecondMemberRole", Gauge, "1.3.6.1.4.1.3097.6.6.9.0"),
            ],
            ..Module::default()
        }],
        "switch_port" => vec![Module {
            walk: &STATUS,
            of_up: &COUNTERS,
            index: "ifIndex",
            ..Module::default()
        }],
        "if_mib" => vec![Module {
            walk: &ALL,
            names: &[
                ("ifAlias", Text, "1.3.6.1.2.1.31.1.1.1.18"),
                ("ifDescr", Text, "1.3.6.1.2.1.2.2.1.2"),
                ("ifName", Text, "1.3.6.1.2.1.31.1.1.1.1"),
            ],
            index: "ifIndex",
            ..Module::default()
        }],
        "cisco_resources" => vec![
            Module {
                walk: &[
                    ("cpmCPUTotal5min", Gauge, "1.3.6.1.4.1.9.9.109.1.1.1.1.5"),
                    ("cpmCPUTotal5minRev", Gauge, "1.3.6.1.4.1.9.9.109.1.1.1.1.8"),
                ],
                index: "cpmCPUTotalIndex",
                ..Module::default()
            },
            Module {
                walk: &[
                    ("ciscoMemoryPoolUsed", Gauge, "1.3.6.1.4.1.9.9.48.1.1.1.5"),
                    ("ciscoMemoryPoolFree", Gauge, "1.3.6.1.4.1.9.9.48.1.1.1.6"),
                ],
                index: "ciscoMemoryPoolType",
                ..Module::default()
            },
        ],
        _ => vec![],
    }
}

fn oid(s: &str) -> Oid {
    s.split('.')
        .map(|p| p.parse().expect("written above"))
        .collect()
}

fn row(o: &Oid) -> u32 {
    o.last().copied().unwrap_or(0)
}

/// A number as Prometheus gets it: a 64-bit counter wraps at 2^53, the last
/// whole number a float holds, as it does with the SNMP Exporter.
fn number(v: &Value) -> Option<String> {
    match v {
        Value::Integer(n) => Some(n.to_string()),
        Value::Unsigned(n) | Value::Ticks(n) => Some(n.to_string()),
        Value::Counter64(n) => Some((n % (1 << 53)).to_string()),
        _ => None,
    }
}

fn quoted(v: &Value) -> String {
    let mut s = String::from("\"");
    if let Value::Octets(b) = v {
        // One replacement character for bytes in a row that are no UTF-8.
        let mut bad = false;
        for part in b.utf8_chunks() {
            if !part.valid().is_empty() {
                bad = false;
            }
            for c in part.valid().chars() {
                match c {
                    '\\' => s.push_str("\\\\"),
                    '"' => s.push_str("\\\""),
                    '\n' => s.push_str("\\n"),
                    c => s.push(c),
                }
            }
            if !part.invalid().is_empty() && !bad {
                s.push('\u{fffd}');
                bad = true;
            }
        }
    }
    s.push('"');
    s
}

struct Page<'a>(&'a mut String);

impl Page<'_> {
    fn family(&mut self, m: &Metric, lines: impl Iterator<Item = (String, String)>) {
        let mut first = true;
        for (labels, n) in lines {
            if first {
                let kind = if m.1 == Counter { "counter" } else { "gauge" };
                let _ = writeln!(self.0, "# TYPE {} {kind}", m.0);
                first = false;
            }
            let _ = writeln!(self.0, "{}{labels} {n}", m.0);
        }
    }
}

/// Reads one module of a device onto the page.
pub fn read(s: &mut Session, m: &Module, page: &mut String) -> Result<(), Error> {
    let mut page = Page(page);
    if !m.get.is_empty() {
        let oids: Vec<Oid> = m.get.iter().map(|x| oid(x.2)).collect();
        for (x, v) in m.get.iter().zip(s.get(&oids)?) {
            let line = match (x.1, &v) {
                (Text, Value::Octets(_)) => {
                    Some((format!("{{{}={}}}", x.0, quoted(&v)), "1".to_owned()))
                }
                _ => number(&v).map(|n| (String::new(), n)),
            };
            page.family(x, line.into_iter());
        }
    }
    if m.walk.is_empty() {
        return Ok(());
    }
    let cols: Vec<Oid> = m.walk.iter().chain(m.names).map(|x| oid(x.2)).collect();
    let table = s.columns(&cols)?;
    let (data, names) = table.split_at(m.walk.len());
    let mut labels: BTreeMap<u32, String> = BTreeMap::new();
    for (o, _) in data.iter().flatten() {
        labels
            .entry(row(o))
            .or_insert_with(|| format!("{{{}=\"{}\"", m.index, row(o)));
    }
    for (x, column) in m.names.iter().zip(names) {
        let have: BTreeMap<u32, &Value> = column.iter().map(|(o, v)| (row(o), v)).collect();
        for (i, l) in &mut labels {
            let _ = write!(
                l,
                ",{}={}",
                x.0,
                have.get(i).map_or("\"\"".into(), |v| quoted(v))
            );
        }
    }
    for l in labels.values_mut() {
        l.push('}');
    }
    let line = |i: u32, v: &Value| Some((labels.get(&i)?.clone(), number(v)?));
    for (x, column) in m.walk.iter().zip(data) {
        page.family(x, column.iter().filter_map(|(o, v)| line(row(o), v)));
    }
    if m.of_up.is_empty() {
        return Ok(());
    }
    let up: Vec<u32> = data[1]
        .iter()
        .filter(|(_, v)| *v == Value::Integer(1))
        .map(|(o, _)| row(o))
        .collect();
    let mut oids = Vec::with_capacity(up.len() * m.of_up.len());
    for x in m.of_up {
        let base = oid(x.2);
        oids.extend(up.iter().map(|&i| {
            let mut o = base.clone();
            o.push(i);
            o
        }));
    }
    let values = s.get(&oids)?;
    for (x, column) in m.of_up.iter().zip(values.chunks(up.len().max(1))) {
        page.family(x, up.iter().zip(column).filter_map(|(&i, v)| line(i, v)));
    }
    Ok(())
}
