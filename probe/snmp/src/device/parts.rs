//! What a device measures of itself: the light of its transceivers,
//! temperatures, fans, power supplies, and power over Ethernet.

use std::collections::HashMap;

use super::question::{Hardware, Part};
use super::report::{Budget, Interface, Optic, PartState, Parts, PoePort};
use super::table::{Section, Status, Table, cell, int, oid, printable, single, text};
use super::{GENTLE, HOLD, MINUTE, Reader, held, instance, mib, of};
use crate::ber::{Oid, Value};

/// `SensorDataType`, the same in both MIBs.
const DBM: i64 = 14;
const OK: i64 = 1;
const MAX_SENSORS: usize = 8192;
/// So many names of sensors are asked for at a time.
const NAMES: usize = 20;

/// Which sensors measure light. A switch has one for every temperature,
/// voltage and fan too, and is slow to answer for them.
#[derive(Default)]
pub struct Sensors {
    pub at: Option<i64>,
    /// In ENTITY-SENSOR-MIB, not in Cisco's.
    standard: bool,
    list: Vec<Sensor>,
    /// Those whose scale or precision was not answered.
    unread: usize,
}

#[derive(Clone, Copy)]
struct Sensor {
    entity: i64,
    scale: i64,
    precision: i64,
}

/// `value` as the sensor's scale (yocto(1) to yotta(17), units(9)) and
/// precision have it, to a hundredth; None for what no transceiver measures.
fn measured(value: i64, scale: i64, precision: i64) -> Option<f64> {
    if !(1..=17).contains(&scale) || !(-8..=9).contains(&precision) {
        return None;
    }
    let ten: f64 = format!("1e{}", (scale - 9) * 3 - precision).parse().ok()?;
    let v = value as f64 * ten;
    (-100.0..=100.0)
        .contains(&v)
        .then(|| (v * 100.0).round() / 100.0)
}

/// Temperatures, fans, supplies and `PoE` are read so rarely, and not in the
/// first read of a switch, which a new device waits for.
const EVERY: i64 = 9 * MINUTE;
const MAX_PARTS: usize = 256;
const MAX_POE_PORTS: usize = 1024;
/// pethPsePortDetectionStatus: it powers something.
const DELIVERING: i64 = 3;

/// Which parts there are.
#[derive(Default)]
pub struct Memo {
    at: Option<i64>,
    learned: Option<i64>,
    /// The switch was read before.
    seen: bool,
    temperatures: Vec<Known>,
    fans: Vec<Known>,
    supplies: Vec<Known>,
    /// Members of the stack that can power devices.
    members: Vec<i64>,
    /// Member and port to entity.
    entities: HashMap<(i64, i64), i64>,
    /// It has Cisco's table with the watts of each port.
    watts: bool,
}

struct Known {
    index: i64,
    limit: i64,
    name: String,
}

impl Reader<'_, '_> {
    fn sensor(&self, column: u32) -> Oid {
        let table = if self.m.sensors.standard {
            mib::SENSOR_STD
        } else {
            mib::SENSOR
        };
        oid(table, &[column])
    }

    /// The list follows the entities of this read: a module that was put in
    /// or taken out changes those.
    pub(super) fn optics(&mut self) {
        let known = self.m.entity.at.is_some() && held(self.m.sensors.at, self.at, HOLD);
        if !known && !self.sensors() {
            return;
        }
        let (value, status) = (self.sensor(4), self.sensor(5));
        let list = self.m.sensors.list.clone();
        let names: Vec<Oid> = list
            .iter()
            .flat_map(|x| [instance(&value, x.entity), instance(&status, x.entity)])
            .collect();
        let v = match self.s.get(&names) {
            Ok(v) => v,
            Err(e) => return self.finish(Part::Optics, Section::failed(e)),
        };
        let mut bad = self.m.sensors.unread;
        for (i, x) in list.iter().enumerate() {
            let Some(n) = of(&v, 2 * i) else {
                bad += 1;
                self.m.sensors.at = None; // gone: read the list again
                continue;
            };
            let dbm = measured(n, x.scale, x.precision);
            self.r.optics.push(Optic {
                entity: x.entity,
                name: String::new(),
                dbm: dbm.unwrap_or(0.0),
                ok: dbm.is_some() && of(&v, 2 * i + 1) == Some(OK),
            });
        }
        self.sensor_names();
        let s = Section::of(Status::Complete, None, self.r.optics.len(), bad);
        self.finish(Part::Optics, s);
    }

    /// Finds the sensors: one column for all, and the scale and precision of
    /// those that measure light.
    fn sensors(&mut self) -> bool {
        self.m.sensors = Sensors::default();
        let was = self.s.gentle(GENTLE);
        let found = self.find_sensors();
        self.s.usual(was);
        found
    }

    fn find_sensors(&mut self) -> bool {
        let kind = self.sensor(1);
        let mut t = Table::read(self.s, &[kind.as_slice()], MAX_SENSORS);
        if t.status == Status::Empty {
            self.m.sensors.standard = true;
            let kind = self.sensor(1);
            t = Table::read(self.s, &[kind.as_slice()], MAX_SENSORS);
        }
        match t.status {
            Status::Complete => {}
            Status::Empty => {
                self.finish(Part::Optics, Section::just(Status::Unsupported));
                return false;
            }
            _ => {
                self.finish(Part::Optics, t.section(0, 0));
                return false;
            }
        }
        let light: Vec<i64> = t
            .rows
            .iter()
            .filter(|(_, row)| int(cell(row, 0)) == Some(DBM))
            .filter_map(|(i, _)| single(i))
            .collect();
        let (scale, precision) = (self.sensor(2), self.sensor(3));
        let names: Vec<Oid> = light
            .iter()
            .flat_map(|&e| [instance(&scale, e), instance(&precision, e)])
            .collect();
        let v = match self.s.get(&names) {
            Ok(v) => v,
            Err(e) => {
                self.finish(Part::Optics, Section::failed(e));
                return false;
            }
        };
        let m = &mut self.m.sensors;
        for (i, entity) in light.into_iter().enumerate() {
            match (of(&v, 2 * i), of(&v, 2 * i + 1)) {
                (Some(scale), Some(precision)) => m.list.push(Sensor {
                    entity,
                    scale,
                    precision,
                }),
                _ => m.unread += 1,
            }
        }
        if m.unread == 0 {
            m.at = Some(self.at);
        }
        true
    }

    /// Names each sensor after its entity ("Te1/1/1 Receive Power Sensor"),
    /// from this read or asked for by itself.
    fn sensor_names(&mut self) {
        let mut names: HashMap<i64, String> = HashMap::new();
        for e in &self.r.entities {
            let name = [&e.name, &e.descr].into_iter().find(|n| !n.is_empty());
            if let Some(n) = name {
                names.insert(e.index, n.clone());
            }
        }
        let missing: Vec<i64> = self
            .r
            .optics
            .iter()
            .map(|o| o.entity)
            .filter(|e| !names.contains_key(e))
            .collect();
        for some in missing.chunks(NAMES) {
            if self.s.over().is_some() || self.s.spent() {
                break;
            }
            let ask: Vec<Oid> = some.iter().map(|&e| instance(mib::ENT_NAME, e)).collect();
            let Ok(v) = self.s.get(&ask) else { break };
            for (&e, v) in some.iter().zip(&v) {
                if let Value::Octets(b) = v {
                    names.insert(e, printable(b));
                }
            }
        }
        for o in &mut self.r.optics {
            o.name = names
                .remove(&o.entity)
                .filter(|n| !n.is_empty())
                .unwrap_or_else(|| format!("entPhysicalIndex {}", o.entity));
        }
    }

    pub(super) fn hardware(&mut self) {
        let m = &mut self.m.parts;
        let seen = std::mem::replace(&mut m.seen, true);
        if self.q.hardware == Hardware::Now || seen && !held(m.at, self.at, EVERY) {
            let was = self.s.gentle(GENTLE);
            self.r.hardware = self.read_parts();
            self.s.usual(was);
        }
    }

    fn read_parts(&mut self) -> Option<Parts> {
        if !held(self.m.parts.learned, self.at, HOLD) {
            self.learn_parts()?;
        }
        let m = &self.m.parts;
        let mut names = vec![];
        for x in &m.temperatures {
            names.push(instance(mib::TEMP_VALUE, x.index));
            names.push(instance(mib::TEMP_STATE, x.index));
        }
        names.extend(m.fans.iter().map(|x| instance(mib::FAN_STATE, x.index)));
        let supplies = m.supplies.iter();
        names.extend(supplies.map(|x| instance(mib::SUPPLY_STATE, x.index)));
        for &g in &m.members {
            names.push(instance(mib::POE_WATTS, g));
            names.push(instance(mib::POE_STATE, g));
            names.push(instance(mib::POE_USED, g));
        }
        let mut out = Parts::default();
        if names.is_empty() {
            self.m.parts.at = Some(self.at); // has none of it
            return Some(out);
        }
        let v = self.s.get(&names).ok()?;
        let mut v = v.iter().map(|v| int(Some(v)));
        let mut next = || v.next().flatten();
        let m = &self.m.parts;
        for x in &m.temperatures {
            let celsius = next().filter(|c| (-99..300).contains(c));
            out.temperatures.push(PartState {
                name: x.name.clone(),
                celsius,
                state: next().unwrap_or(0),
                limit: x.limit,
            });
        }
        let mut states = |list: &[Known]| {
            let of = |x: &Known| PartState {
                name: x.name.clone(),
                celsius: None,
                state: next().unwrap_or(0),
                limit: 0,
            };
            list.iter().map(of).collect()
        };
        out.fans = states(&m.fans);
        out.supplies = states(&m.supplies);
        let mut left = false;
        for &member in &m.members {
            let (watts, state, used) = (next(), next(), next());
            if let (Some(watts), Some(used)) = (watts, used) {
                out.budgets.push(Budget {
                    member,
                    watts,
                    used,
                    ok: state == Some(OK),
                });
            } else {
                left = true;
            }
        }
        if left {
            self.m.parts.learned = None; // a member is gone: read the lists again
        }
        if !self.m.parts.members.is_empty() {
            out.ports = self.poe_ports()?;
        }
        self.m.parts.at = Some(self.at);
        Some(out)
    }

    /// Which parts there are. A read that failed is made again next time.
    fn learn_parts(&mut self) -> Option<()> {
        let seen = self.m.parts.seen;
        self.m.parts = Memo {
            seen,
            at: self.m.parts.at,
            ..Memo::default()
        };
        self.m.parts.temperatures = self.known(&[mib::TEMP_DESCR, mib::TEMP_LIMIT])?;
        self.m.parts.fans = self.known(&[mib::FAN_DESCR])?;
        self.m.parts.supplies = self.known(&[mib::SUPPLY_DESCR])?;
        let t = Table::read(self.s, &[mib::POE_WATTS], MAX_PARTS);
        t.status.usable().then_some(())?;
        self.m.parts.members = t.rows.keys().filter_map(|i| single(i)).collect();
        if !self.m.parts.members.is_empty() {
            let t = Table::read(self.s, &[mib::POE_PORT_ENTITY], MAX_POE_PORTS);
            t.status.usable().then_some(())?;
            self.m.parts.watts = !t.rows.is_empty();
            for (i, row) in &t.rows {
                if let (&[member, port], Some(e @ 1..)) = (i.as_slice(), int(cell(row, 0))) {
                    let at = (member.into(), port.into());
                    self.m.parts.entities.insert(at, e);
                }
            }
        }
        self.m.parts.learned = Some(self.at);
        Some(())
    }

    /// Name and, in the second column, limit of the parts of one kind.
    fn known(&mut self, cols: &[&[u32]]) -> Option<Vec<Known>> {
        let t = Table::read(self.s, cols, MAX_PARTS);
        t.status.usable().then(|| {
            t.rows
                .iter()
                .filter_map(|(i, row)| {
                    Some(Known {
                        index: single(i)?,
                        name: text(cell(row, 0)),
                        limit: int(cell(row, 1)).unwrap_or(0),
                    })
                })
                .collect()
        })
    }

    /// The state of every port that can power a device, and the watts of
    /// those that do.
    fn poe_ports(&mut self) -> Option<Vec<PoePort>> {
        let t = Table::read(self.s, &[mib::POE_STATUS], MAX_POE_PORTS);
        t.status.usable().then_some(())?;
        let of_entity: HashMap<i64, i64> = self.r.aliases.iter().copied().collect();
        let of_number = numbered(&self.r.interfaces);
        let mut out = vec![];
        let (mut names, mut asked) = (vec![], vec![]);
        for (i, row) in &t.rows {
            let (&[member, number], Some(status)) = (i.as_slice(), int(cell(row, 0))) else {
                continue;
            };
            let at = (i64::from(member), i64::from(number));
            let entity = self.m.parts.entities.get(&at);
            let interface = entity.and_then(|e| of_entity.get(e)).filter(|&&n| n != 0);
            if status == DELIVERING && self.m.parts.watts {
                names.push(oid(mib::POE_PORT_USED, i));
                asked.push(out.len());
            }
            out.push(PoePort {
                member: at.0,
                number: at.1,
                interface: *interface.or_else(|| of_number.get(&at)).unwrap_or(&0),
                status,
                milliwatts: None,
            });
        }
        // The states are worth showing without the watts.
        let v = self.s.get(&names).unwrap_or_default();
        for (v, k) in v.iter().zip(asked) {
            out[k].milliwatts = int(Some(v)).filter(|n| (0..1_000_000).contains(n));
        }
        Some(out)
    }
}

/// Interfaces by member and port number, for a switch that does not say which
/// one a `PoE` port is: port 8 of member 1 is Gi1/0/8. A number two
/// interfaces share (Gi1/0/1 and Te1/0/1) is nobody's.
fn numbered(list: &[Interface]) -> HashMap<(i64, i64), i64> {
    let mut out: HashMap<(i64, i64), Option<i64>> = HashMap::new();
    for x in list {
        let at = match slots(&x.name)[..] {
            [member, 0, port] => (member, port),
            [0, port] => (1, port), // Fa0/8 of one that does not stack
            _ => continue,
        };
        out.entry(at)
            .and_modify(|n| *n = None)
            .or_insert(Some(x.index));
    }
    out.into_iter()
        .filter_map(|(at, n)| Some((at, n?)))
        .collect()
}

/// The numbers of a port name: 1, 0, 8 of Gi1/0/8; none for a name with
/// anything after them (a subinterface).
fn slots(name: &str) -> Vec<i64> {
    let at = name.find(|c: char| c.is_ascii_digit());
    let Some(at) = at.filter(|&at| at > 0) else {
        return vec![];
    };
    let number = |p: &str| match p {
        "" => Some(0),
        p if p.bytes().all(|c| c.is_ascii_digit()) => p.parse().ok().filter(|n| *n <= 1_000_000),
        _ => None,
    };
    name[at..]
        .split('/')
        .map(number)
        .collect::<Option<_>>()
        .unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn light() {
        assert_eq!(measured(-25, 9, 1), Some(-2.5));
        assert_eq!(measured(-2512, 8, 0), Some(-2.51));
        assert_eq!(measured(-100, 9, 0), Some(-100.0));
        assert_eq!(measured(-101, 9, 0), None);
        assert_eq!(measured(1, 18, 0), None);
        assert_eq!(measured(1, 9, 10), None);
    }

    #[test]
    fn port_numbers() {
        assert_eq!(slots("Gi1/0/8"), [1, 0, 8]);
        assert_eq!(slots("GigabitEthernet0/8"), [0, 8]);
        for name in ["Gi1/0/8.100", "8", "Vlan"] {
            assert_eq!(slots(name), [0; 0], "{name}");
        }
    }
}
