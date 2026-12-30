//! Addresses: the ARP table, and what an uplink is known by.

use std::net::Ipv4Addr;

use super::question::Part;
use super::report::{Address, ArpEntry, Route, Wan};
use super::table::{Columns, Section, Status, Table, address, bytes, cell, exists, int, oid, text};
use super::{HOLD, Reader, held, mib};
use crate::ber::Value;

const MAX_ARP_ROWS: usize = 16_384;
/// ipNetToMediaType and ipNetToPhysicalType.
const INVALID: i64 = 2;

struct Parsed {
    entries: Vec<ArpEntry>,
    bad: usize,
    invalid: usize,
    /// Rows of IPv4 addresses, and of others.
    v4: bool,
    other: bool,
}

/// The entries of ipNetToPhysical (`physical`) or ipNetToMedia.
fn entries(t: &Columns, physical: bool) -> Parsed {
    let mut p = Parsed {
        entries: vec![],
        bad: 0,
        invalid: 0,
        v4: false,
        other: false,
    };
    t.each(|i, row| {
        // Index: interface, then the address; in ipNetToPhysical with its
        // kind and length before it.
        let place = match (physical, i) {
            (true, [(1..), kind, _, _, ..]) if *kind != 1 => {
                p.other = true;
                return;
            }
            (true, [interface @ (1..), _, 4, ip @ ..]) if !ip.is_empty() => {
                p.v4 = true;
                bytes::<4>(ip).map(|ip| (interface, ip))
            }
            (true, [(1..), _, _, _, ..]) => {
                p.v4 = true;
                None
            }
            (false, [interface @ (1..), ip @ ..]) => bytes::<4>(ip).map(|ip| (interface, ip)),
            _ => None,
        };
        let Some((&interface, ip)) = place else {
            p.bad += 1;
            return;
        };
        let ip = Ipv4Addr::from(ip);
        let kind = int(row[1]);
        let mac = match row[0] {
            Some(Value::Octets(b)) => <[u8; 6]>::try_from(b.as_slice()).ok(),
            _ => None,
        };
        // A device's own address: not empty, not one for many.
        let mac = mac.filter(|m| m[0] & 1 == 0 && *m != [0; 6]);
        match mac {
            Some(mac)
                if !(ip.is_multicast() || ip.is_unspecified() || ip.is_broadcast())
                    && kind != Some(INVALID) =>
            {
                p.entries.push(ArpEntry {
                    ip,
                    mac,
                    interface: interface.into(),
                    kind: kind.unwrap_or(0),
                    source: if physical {
                        "ip_net_to_physical"
                    } else {
                        "ip_net_to_media"
                    },
                });
            }
            _ => p.invalid += 1,
        }
    });
    p
}

fn columns(physical: bool) -> [&'static [u32]; 2] {
    if physical {
        [mib::ARP_PHYSICAL, mib::ARP_PHYSICAL_TYPE]
    } else {
        [mib::ARP_MEDIA, mib::ARP_MEDIA_TYPE]
    }
}

impl Reader<'_, '_> {
    /// ipNetToPhysical, or ipNetToMedia where that is empty or has no IPv4.
    pub(super) fn arp(&mut self) {
        let most = if self.q.arp_rows == 0 {
            MAX_ARP_ROWS
        } else {
            self.q.arp_rows
        };
        let mut physical = !held(self.m.no_physical_arp, self.at, HOLD);
        let some = self.svis();
        if !some.is_empty() {
            let t = self.arp_of(most, physical, &some);
            let p = entries(&t, physical);
            if !p.entries.is_empty() || t.error.is_some() {
                self.r.arp_interfaces = some;
                return self.arp_is(&t, p);
            }
        }
        let mut t = Columns::none(&columns(true));
        if physical {
            t = Columns::read(self.s, &columns(true), most);
        }
        let mut p = entries(&t, physical);
        if t.status == Status::Empty || t.status == Status::Complete && !p.v4 && p.other {
            let asked = physical;
            physical = false;
            self.r.arp_invalid += p.invalid;
            t = Columns::read(self.s, &columns(physical), most);
            p = entries(&t, physical);
            if asked && t.status == Status::Complete && !p.entries.is_empty() {
                self.m.no_physical_arp = Some(self.at);
            }
        }
        self.arp_is(&t, p);
    }

    fn arp_is(&mut self, t: &Columns, p: Parsed) {
        self.r.arp_invalid += p.invalid;
        self.r.arp = p.entries;
        self.finish(Part::Arp, t.section(self.r.arp.len(), p.bad));
    }

    /// The part of the table that belongs to these interfaces: its index
    /// begins with them.
    fn arp_of(&mut self, most: usize, physical: bool, interfaces: &[i64]) -> Columns {
        let cols = columns(physical);
        let mut out = Columns::none(&cols);
        for &i in interfaces {
            let index = [i as u32, 1]; // 1: IPv4
            let index = if physical { &index[..] } else { &index[..1] };
            let of = cols.map(|c| oid(c, index));
            out.append(Columns::read(
                self.s,
                &[of[0].as_slice(), of[1].as_slice()],
                most,
            ));
            if out.error.is_some() {
                break;
            }
        }
        out
    }

    /// The interfaces the device has in the VLANs asked for, in order; none
    /// when it has none in one of them, or they are not known yet.
    fn svis(&self) -> Vec<i64> {
        let of = self.q.arp_vlans.iter().map(|v| self.m.svis.get(v).copied());
        let mut all: Vec<i64> = of.collect::<Option<_>>().unwrap_or_default();
        all.sort_unstable();
        all
    }

    /// The interface that has each address, and the default routes.
    pub(super) fn wan(&mut self) {
        let t = Table::read(self.s, &[mib::ADDRESS_IF, mib::ADDRESS_MASK], 0);
        let mut addresses = vec![];
        let mut bad = 0;
        for (i, row) in &t.rows {
            let interface = int(cell(row, 0)).filter(|&n| n > 0);
            let (Some(ip), Some(interface)) = (bytes::<4>(i), interface) else {
                bad += 1;
                continue;
            };
            addresses.push(Address {
                ip: ip.into(),
                interface,
                mask: address(cell(row, 1)).map_or(String::new(), |_| text(cell(row, 1))),
            });
        }
        let address_section = t.section(addresses.len(), bad);
        let t = Table::read(self.s, &[mib::CIDR_HOP, mib::CIDR_IF], 0);
        let mut routes = vec![];
        bad = 0;
        for row in t.rows.values() {
            let Some(hop) = address(cell(row, 0)) else {
                bad += 1;
                continue;
            };
            routes.push(Route {
                hop,
                interface: int(cell(row, 1)).filter(|&n| n > 0).unwrap_or(0),
                table: "cidr",
            });
        }
        let cidr = t.section(routes.len(), bad);
        let legacy = if routes.is_empty() {
            self.old_route(&mut routes)
        } else {
            Section::just(Status::NotRequested)
        };
        let status = [cidr, legacy]
            .iter()
            .filter(|s| s.status != Status::NotRequested)
            .fold(address_section.status, |all, s| all.worst(s.status));
        self.finish(
            Part::Wan,
            Section {
                rows: addresses.len() + routes.len(),
                ..Section::just(status)
            },
        );
        self.r.wan = Some(Wan {
            addresses,
            address: address_section,
            routes,
            cidr,
            legacy,
        });
    }

    /// The default route in the table of RFC 1213.
    fn old_route(&mut self, routes: &mut Vec<Route>) -> Section {
        let names = [mib::ROUTE_HOP.to_vec(), mib::ROUTE_IF.to_vec()];
        let v = match self.s.get(&names) {
            Ok(v) => v,
            Err(e) => return Section::failed(e),
        };
        if !exists(&v[0]) {
            return Section::just(Status::Empty);
        }
        let Some(hop) = address(Some(&v[0])) else {
            return Section {
                parse_errors: 1,
                ..Section::just(Status::ParseError)
            };
        };
        routes.push(Route {
            hop,
            interface: int(Some(&v[1])).filter(|&n| n > 0).unwrap_or(0),
            table: "rfc1213",
        });
        Section::complete(1)
    }
}
