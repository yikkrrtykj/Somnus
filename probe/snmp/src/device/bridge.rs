//! Forwarding tables: which MAC is behind which port.
//!
//! Q-BRIDGE-MIB has them by VLAN, BRIDGE-MIB has one. A Cisco IOS switch
//! keeps a BRIDGE-MIB for every VLAN: the community alone shows VLAN 1,
//! another one is read with "community@VLAN". Without that a stage switch,
//! whose seats are not in VLAN 1, answers with an empty table.

use std::collections::{HashMap, HashSet};

use super::question::Part;
use super::report::{Learned, Report};
use super::table::{Columns, Mac, Section, Status, Table, bytes, cell, int, oid, single};
use super::{BRIDGE_HOLD, HOLD, Reader, held, instance, instances, mib};
use crate::ber::Oid;
use crate::snmp::Error;

/// dot1dTpFdbStatus.
const LEARNED: i64 = 3;
/// The address that port security keeps on a port.
const MGMT: i64 = 5;
/// So many reads in a row a VLAN may leave unanswered before it is taken for
/// one the switch does not have, and asked again only every `BRIDGE_HOLD`.
const VLAN_FAILS: u32 = 3;
/// How long the ports of the access points are good.
const AP_HOLD: i64 = BRIDGE_HOLD;
/// Bounds of one search for access points.
const MAX_APS: usize = 256;
const MAX_AP_VLANS: usize = 8;

const NOT_WHOLE: Error = Error::Protocol("table not read whole");

type Ports = HashMap<i64, i64>;

#[derive(Default)]
pub struct Memo {
    /// Bridge port to ifIndex.
    at: Option<i64>,
    ports: Ports,
    /// When Q-BRIDGE-MIB was found empty although BRIDGE-MIB was not.
    no_qbridge: Option<i64>,
    /// When the tables without a VLAN were found empty although the VLANs
    /// had entries.
    no_plain: Option<i64>,
    vlans: HashMap<i64, Vlan>,
    seats: SeatVlans,
    aps: Aps,
}

#[derive(Default)]
struct Vlan {
    at: Option<i64>,
    ports: Ports,
    /// Bridge ports its table does not have even right after it was read (the
    /// uplink on some models).
    strange: HashSet<i64>,
    sizes: HashMap<Oid, usize>,
    /// It answered at least once.
    seen: bool,
    fails: u32,
    failed: Option<i64>,
    good: Option<i64>,
}

impl Vlan {
    fn silent(&self, now: i64) -> bool {
        self.fails >= VLAN_FAILS && held(self.failed, now, BRIDGE_HOLD)
    }
}

/// The VLANs the switch says its seat ports are in.
#[derive(Default)]
struct SeatVlans {
    at: Option<i64>,
    seats: Vec<i64>,
    vlans: Vec<i64>,
}

/// Where the access points were found last.
#[derive(Default)]
struct Aps {
    at: Option<i64>,
    macs: Vec<Mac>,
    vlans: Vec<i64>,
    found: Vec<Learned>,
}

fn vlan_number(n: i64) -> bool {
    (1..=4094).contains(&n)
}

fn port_table(t: &Table) -> Ports {
    t.rows
        .iter()
        .filter_map(|(i, row)| Some((single(i)?, int(cell(row, 0)).filter(|&n| n > 0)?)))
        .collect()
}

/// Appends the learned entries of a table to the report. Gives the rows that
/// make no sense, and how many of these only lack their bridge port.
fn parse(t: &Columns, qbridge: bool, ports: &Ports, r: &mut Report) -> (usize, usize) {
    let (mut bad, mut unmapped) = (0, 0);
    t.each(|i, row| {
        let (fdb, mac) = match (qbridge, i) {
            (true, [fdb, mac @ ..]) => (i64::from(*fdb), bytes(mac)),
            (true, []) => (0, None),
            (false, mac) => (0, bytes(mac)),
        };
        let (Some(mac), Some(port)) = (mac, int(row[0])) else {
            bad += 1;
            return;
        };
        // Without a status that says so an entry is not taken for learned.
        match int(row[1]) {
            None => r.status_missing += 1,
            Some(LEARNED) => {
                if let Some(&interface) = ports.get(&port) {
                    r.fdb.push(Learned {
                        mac,
                        fdb,
                        interface,
                    });
                } else {
                    bad += 1;
                    unmapped += 1;
                }
            }
            Some(_) => r.not_learned += 1,
        }
    });
    (bad, unmapped)
}

impl Reader<'_, '_> {
    /// The seats' VLANs are read after the tables without one where it takes
    /// that, and the access points looked up last.
    pub(super) fn fdb(&mut self) {
        self.tables();
        self.aps();
    }

    fn tables(&mut self) {
        let seats = !self.q.seats.is_empty();
        let known = seats && held(self.m.bridge.no_plain, self.at, BRIDGE_HOLD);
        if known {
            self.finish(Part::Fdb, Section::just(Status::Empty));
        } else {
            self.plain();
        }
        let plain = self.section(Part::Fdb);
        let rows = self.r.fdb.len();
        let qbridge = self.r.fdb.iter().any(|e| e.fdb > 0);
        // A BRIDGE-MIB answer is VLAN 1 only: it never says that the seats of
        // the other VLANs are empty.
        let placed = qbridge
            && self
                .r
                .fdb
                .iter()
                .any(|e| self.q.seats.contains(&e.interface));
        if matches!(plain.status, Status::Timeout | Status::Truncated)
            || self.s.over().is_some()
            || self.s.spent()
            || !seats
            || !self.made_by(mib::CISCO)
            || placed
        {
            return;
        }
        let (answered, failure) = self.seats();
        let all = self.r.fdb.len();
        match failure {
            Some(e) if !qbridge => {
                let s = Section {
                    rows: all,
                    ..Section::failed(e)
                };
                self.finish(Part::Fdb, s);
            }
            _ if answered && rows == 0 => {
                // What it says without a VLAN (nothing, or that it cannot)
                // is not about the seats.
                if !known && all > 0 {
                    self.m.bridge.no_plain = Some(self.at);
                }
                let s = if all > 0 {
                    Section::complete(all)
                } else {
                    Section::just(Status::Empty)
                };
                self.finish(Part::Fdb, s);
            }
            _ if answered => self.finish(Part::Fdb, Section { rows: all, ..plain }),
            _ => {}
        }
    }

    /// Q-BRIDGE, or BRIDGE where that is empty.
    fn plain(&mut self) {
        let known = held(self.m.bridge.at, self.at, BRIDGE_HOLD);
        if !known && (self.probe(Part::Fdb, &[mib::BRIDGE_PORTS]).is_none() || !self.bridge_ports())
        {
            return;
        }
        let q = [mib::QFDB_PORT, mib::QFDB_STATUS];
        let mut qbridge = !held(self.m.bridge.no_qbridge, self.at, HOLD);
        let mut t = Columns::none(&q);
        if qbridge {
            t = Columns::read(self.s, &q, self.q.fdb_rows);
        }
        if t.status == Status::Empty {
            let cols = [mib::FDB_PORT, mib::FDB_STATUS];
            t = Columns::read(self.s, &cols, self.q.fdb_rows);
            if qbridge && t.status == Status::Complete {
                self.m.bridge.no_qbridge = Some(self.at);
            }
            qbridge = false;
        }
        let (mut bad, unmapped) = parse(&t, qbridge, &self.m.bridge.ports, &mut self.r);
        if known && unmapped > 0 {
            // A port the remembered table does not have: read that again.
            if !self.bridge_ports() {
                return;
            }
            self.r.fdb.clear();
            (self.r.status_missing, self.r.not_learned) = (0, 0);
            bad = parse(&t, qbridge, &self.m.bridge.ports, &mut self.r).0;
        }
        self.finish(Part::Fdb, t.section(self.r.fdb.len(), bad));
    }

    fn bridge_ports(&mut self) -> bool {
        self.m.bridge.at = None;
        let t = Table::read(self.s, &[mib::BRIDGE_PORT_IF], 0);
        if !t.status.usable() {
            self.finish(Part::Fdb, t.section(0, 0));
            return false;
        }
        self.m.bridge.ports = port_table(&t);
        self.m.bridge.at = Some(self.at);
        true
    }

    /// Does something in one VLAN of the switch.
    fn in_vlan<T>(
        &mut self,
        vlan: i64,
        m: &mut Vlan,
        f: impl FnOnce(&mut Self, &mut Vlan) -> T,
    ) -> T {
        let own = format!("{}@{vlan}", self.s.community);
        let community = std::mem::replace(&mut self.s.community, own);
        let sizes = self.s.memo.sizes.replace(std::mem::take(&mut m.sizes));
        let out = f(self, m);
        m.sizes = std::mem::replace(&mut self.s.memo.sizes, sizes).unwrap_or_default();
        self.s.community = community;
        out
    }

    /// The VLANs of the seat ports, and the players' VLANs too when the
    /// switch does not say it of every seat port.
    fn seat_vlans(&mut self) -> Vec<i64> {
        let m = &self.m.bridge.seats;
        if held(m.at, self.at, BRIDGE_HOLD) && m.seats == self.q.seats {
            return m.vlans.clone();
        }
        let names = instances(mib::VM_VLAN, &self.q.seats);
        let (v, whole) = match self.s.get_some(&names) {
            Ok(v) => (v, true),
            Err((some, _)) => (some, false),
        };
        let said: Vec<i64> = v
            .iter()
            .filter_map(|v| int(Some(v)))
            .filter(|&n| vlan_number(n))
            .collect();
        let more = if whole && said.len() == names.len() {
            &[][..]
        } else {
            &self.q.vlans
        };
        let mut vlans = vec![];
        for &n in said.iter().chain(more) {
            if vlan_number(n) && !vlans.contains(&n) {
                vlans.push(n);
            }
        }
        if whole {
            self.m.bridge.seats = SeatVlans {
                at: Some(self.at),
                seats: self.q.seats.clone(),
                vlans: vlans.clone(),
            };
        }
        vlans
    }

    /// Adds what was learned in the VLANs of the seats, each entry with its
    /// VLAN. Says whether a VLAN was read, and the failure of one that is
    /// known to answer: what it held is then unknown, not nothing. One that
    /// never answered is one the switch does not have, as long as another
    /// one answers.
    fn seats(&mut self) -> (bool, Option<Error>) {
        let mut vlans = self.seat_vlans();
        let before = self.r.fdb.len();
        let named = vlans.len();
        // The players' VLANs last: they are read too when nobody is found in
        // those the switch named.
        for &v in &self.q.vlans {
            if !vlans.contains(&v) {
                vlans.push(v);
            }
        }
        let (mut answered, mut failure, mut silent) = (false, None, None);
        for (i, v) in vlans.into_iter().enumerate() {
            if i >= named && self.r.fdb.len() > before {
                break;
            }
            let mut m = self.m.bridge.vlans.remove(&v).unwrap_or_default();
            if !held(m.good, self.at, BRIDGE_HOLD) {
                m.seen = false; // gone from the switch
            }
            if !m.seen && m.silent(self.at) {
                self.m.bridge.vlans.insert(v, m);
                continue;
            }
            let read = self.in_vlan(v, &mut m, |x, m| x.vlan(v, m));
            let mut over = None;
            match read {
                Ok(all) => {
                    (m.fails, m.seen, m.good, answered) = (0, true, Some(self.at), true);
                    self.r.fdb.extend(all);
                }
                Err(e) => {
                    (m.at, m.failed) = (None, Some(self.at));
                    m.fails += 1;
                    if m.seen {
                        failure = Some(e);
                    } else if failure.is_none() {
                        silent = Some(e);
                    }
                    if self.s.over().is_some() || self.s.spent() {
                        over = Some(e);
                    }
                }
            }
            self.m.bridge.vlans.insert(v, m);
            if over.is_some() {
                return (answered, over);
            }
        }
        if failure.is_none() && !answered {
            failure = silent;
        }
        (answered, failure)
    }

    /// The forwarding table of the VLAN the conversation is in. Its bridge
    /// ports are its own: another VLAN may use the same number for another
    /// port. An entry on a port the table does not have is left out; it says
    /// nothing about the seats.
    fn vlan(&mut self, vlan: i64, m: &mut Vlan) -> Result<Vec<Learned>, Error> {
        let fresh = !held(m.at, self.at, BRIDGE_HOLD);
        if fresh {
            self.vlan_ports(m)?;
        }
        let cols = [mib::FDB_PORT, mib::FDB_STATUS];
        let t = Columns::read(self.s, &cols, self.q.fdb_rows);
        if !t.status.usable() {
            return Err(t.error.unwrap_or(NOT_WHOLE));
        }
        // Some agents leave the whole status column out.
        let statuses = !t.data[1].is_empty();
        let mut rows = vec![];
        t.each(|i, row| {
            let learned = !statuses || matches!(int(row[1]), Some(LEARNED | MGMT));
            if let (Some(mac), Some(port @ 1..), true) = (bytes(i), int(row[0]), learned) {
                rows.push((mac, port));
            }
        });
        let unknown = |p: &i64| !m.ports.contains_key(p) && !m.strange.contains(p);
        if !fresh && rows.iter().any(|(_, p)| unknown(p)) {
            self.vlan_ports(m)?;
        }
        let mut out = Vec::with_capacity(rows.len());
        for (mac, port) in rows {
            match m.ports.get(&port) {
                Some(&interface) => out.push(Learned {
                    mac,
                    fdb: vlan,
                    interface,
                }),
                None => {
                    m.strange.insert(port);
                }
            }
        }
        Ok(out)
    }

    fn vlan_ports(&mut self, m: &mut Vlan) -> Result<(), Error> {
        let t = Table::read(self.s, &[mib::BRIDGE_PORT_IF], 0);
        if !t.status.usable() {
            return Err(t.error.unwrap_or(NOT_WHOLE));
        }
        m.ports = port_table(&t);
        m.strange.clear();
        m.at = Some(self.at);
        Ok(())
    }

    /// Adds the port of each access point that no table so far shows. It
    /// stands in the VLAN of its own management; that table is not walked for
    /// a handful of them, each MAC is asked for by itself, every `AP_HOLD`.
    /// In between what the last search found is added. A search that fails
    /// leaves the rest as it is.
    fn aps(&mut self) {
        let s = self.section(Part::Fdb);
        if self.q.aps.is_empty()
            || self.q.ap_vlans.is_empty()
            || !(s.status.usable() || s.status == Status::Unsupported)
            || !self.made_by(mib::CISCO)
        {
            return;
        }
        let m = &self.m.bridge.aps;
        if !held(m.at, self.at, AP_HOLD) || m.macs != self.q.aps || m.vlans != self.q.ap_vlans {
            let last = std::mem::take(&mut self.m.bridge.aps).found;
            let mut now = Aps {
                at: Some(self.at),
                macs: self.q.aps.clone(),
                vlans: self.q.ap_vlans.clone(),
                found: vec![],
            };
            // The tables without a VLAN are those of VLAN 1.
            let vlans = self.q.ap_vlans.iter().take(MAX_AP_VLANS);
            for &v in vlans.filter(|&&v| v > 1) {
                if self.s.over().is_some() || self.s.spent() {
                    now.at = None;
                    break;
                }
                let mut m = self.m.bridge.vlans.remove(&v).unwrap_or_default();
                let found = self.find(v, &mut m);
                self.m.bridge.vlans.insert(v, m);
                match found {
                    Some(all) => now.found.extend(all),
                    None => now
                        .found
                        .extend(last.iter().filter(|e| e.fdb == v).cloned()),
                }
            }
            self.m.bridge.aps = now;
        }
        let mut known: HashSet<Mac> = self.r.fdb.iter().map(|e| e.mac).collect();
        let before = self.r.fdb.len();
        for e in &self.m.bridge.aps.found {
            if known.insert(e.mac) {
                self.r.fdb.push(e.clone());
            }
        }
        if self.r.fdb.len() > before {
            self.finish(Part::Fdb, Section::complete(self.r.fdb.len()));
        }
    }

    /// Asks one VLAN for the access points that are in no table yet. None:
    /// it did not answer.
    fn find(&mut self, vlan: i64, m: &mut Vlan) -> Option<Vec<Learned>> {
        if m.silent(self.at) {
            return Some(vec![]);
        }
        let shown: HashSet<Mac> = self.r.fdb.iter().map(|e| e.mac).collect();
        let ask: Vec<Mac> = self
            .q
            .aps
            .iter()
            .filter(|a| !shown.contains(*a))
            .take(MAX_APS)
            .copied()
            .collect();
        if ask.is_empty() {
            return Some(vec![]);
        }
        self.in_vlan(vlan, m, |x, m| {
            let names: Vec<Oid> = ask
                .iter()
                .map(|a| oid(mib::FDB_PORT, &a.map(u32::from)))
                .collect();
            let Ok(v) = x.s.get(&names) else {
                m.fails += 1;
                m.failed = Some(x.at);
                return None;
            };
            m.fails = 0;
            let at: Vec<(Mac, i64)> = ask
                .into_iter()
                .zip(v.iter().map(|v| int(Some(v))))
                .filter_map(|(mac, port)| Some((mac, port.filter(|&p| p > 0)?)))
                .collect();
            let mut ports: Vec<i64> = vec![];
            for (_, p) in &at {
                if !ports.contains(p) {
                    ports.push(*p);
                }
            }
            if ports.is_empty() {
                return Some(vec![]);
            }
            let names: Vec<Oid> = ports
                .iter()
                .map(|&p| instance(mib::BRIDGE_PORT_IF, p))
                .collect();
            let v = x.s.get(&names).ok()?;
            let of: Ports = ports
                .into_iter()
                .zip(v.iter().map(|v| int(Some(v)).unwrap_or(0)))
                .collect();
            let found = at.into_iter().map(|(mac, port)| Learned {
                mac,
                fdb: vlan,
                interface: of.get(&port).copied().unwrap_or(0),
            });
            Some(found.filter(|e| e.interface > 0).collect())
        })
    }
}
