//! Who is at the other end: LLDP and CDP.

use std::collections::HashSet;

use super::question::Part;
use super::report::{CdpNeighbour, Chassis, LldpNeighbour};
use super::table::{Section, Status, Table, cell, exists, int, mac_of, printable, text};
use super::{Reader, mib};
use crate::ber::{Oid, Value};

/// How a chassis or a port names itself: these are MACs.
const CHASSIS_MAC: i64 = 4;
const PORT_MAC: i64 = 3;

fn id(v: Option<&Value>, is_mac: bool) -> String {
    match v {
        Some(Value::Octets(b)) if is_mac => mac_of(b),
        Some(Value::Octets(b)) => printable(b),
        _ => String::new(),
    }
}

impl Reader<'_, '_> {
    pub(super) fn lldp(&mut self) {
        let names = [
            mib::LLDP_CHASSIS_SUBTYPE,
            mib::LLDP_CHASSIS,
            mib::BRIDGE_ADDRESS,
        ];
        let names: Vec<Oid> = names.iter().map(|n| n.to_vec()).collect();
        let v = match self.s.get(&names) {
            Ok(v) => v,
            Err(e) => return self.finish(Part::Lldp, Section::failed(e)),
        };
        if !exists(&v[0]) || !exists(&v[1]) {
            return self.finish(Part::Lldp, Section::just(Status::Unsupported));
        }
        let subtype = int(Some(&v[0])).unwrap_or(0);
        let own = id(Some(&v[1]), subtype == CHASSIS_MAC);
        let base = id(Some(&v[2]), true);
        self.r.chassis = Chassis {
            subtype,
            foreign: subtype == CHASSIS_MAC
                && matches!(v[1], Value::Octets(_))
                && !base.is_empty()
                && base != own,
            id: own,
        };
        let cols = [
            mib::LLDP_REM_CHASSIS_SUBTYPE,
            mib::LLDP_REM_CHASSIS,
            mib::LLDP_REM_PORT_SUBTYPE,
            mib::LLDP_REM_PORT,
            mib::LLDP_REM_PORT_DESCR,
            mib::LLDP_REM_NAME,
        ];
        let rem = Table::read(self.s, &cols, self.q.neighbours);
        // Index: when it was heard, local port, number.
        let ports: HashSet<u32> = rem
            .rows
            .keys()
            .filter(|i| i.len() == 3)
            .map(|i| i[1])
            .collect();
        let (mut status, mut error, mut local) = (rem.status, rem.error, None);
        if rem.error.is_none() && !rem.rows.is_empty() {
            let cols = [mib::LLDP_PORT_SUBTYPE, mib::LLDP_PORT, mib::LLDP_PORT_DESCR];
            let t = self.fixed(&cols, |old| {
                ports.iter().all(|p| old.rows.contains_key([*p].as_slice()))
            });
            status = status.worst(t.status);
            error = error.or(t.error);
            local = Some(t);
        }
        let mut bad = 0;
        for (i, row) in &rem.rows {
            let [_, port @ (1..), _] = i[..] else {
                bad += 1;
                continue;
            };
            let chassis_subtype = int(cell(row, 0)).unwrap_or(0);
            let port_subtype = int(cell(row, 2)).unwrap_or(0);
            let here = local.as_ref().and_then(|t| t.rows.get([port].as_slice()));
            let n = LldpNeighbour {
                local_port: port.into(),
                local_port_id: here.map_or(String::new(), |r| text(cell(r, 1))),
                local_port_descr: here.map_or(String::new(), |r| text(cell(r, 2))),
                chassis_subtype,
                chassis: id(cell(row, 1), chassis_subtype == CHASSIS_MAC),
                port_subtype,
                port: id(cell(row, 3), port_subtype == PORT_MAC),
                port_descr: text(cell(row, 4)),
                name: text(cell(row, 5)),
            };
            if n.chassis.is_empty() || n.port.is_empty() && n.port_descr.is_empty() {
                bad += 1;
                continue;
            }
            self.r.lldp.push(n);
        }
        self.finish(
            Part::Lldp,
            Section::of(status, error, self.r.lldp.len(), bad),
        );
    }

    pub(super) fn cdp(&mut self) {
        if self.probe(Part::Cdp, &[mib::CDP_RUN]).is_none() {
            return;
        }
        let cols = [mib::CDP_ADDRESS, mib::CDP_DEVICE, mib::CDP_PORT];
        let t = Table::read(self.s, &cols, self.q.neighbours);
        let mut bad = 0;
        for (i, row) in &t.rows {
            let device = text(cell(row, 1));
            let (&[interface @ (1..), _], false) = (i.as_slice(), device.is_empty()) else {
                bad += 1;
                continue;
            };
            let address = match cell(row, 0) {
                Some(Value::Octets(b)) => match b[..] {
                    [a, b, c, d] => format!("{a}.{b}.{c}.{d}"),
                    _ => String::new(),
                },
                _ => String::new(),
            };
            self.r.cdp.push(CdpNeighbour {
                interface: interface.into(),
                device,
                port: text(cell(row, 2)),
                address,
            });
        }
        self.finish(Part::Cdp, t.section(self.r.cdp.len(), bad));
    }
}
