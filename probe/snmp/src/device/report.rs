//! What was read of a device, as Somnus takes it: the fields are those of
//! Report in internal/ingest/snmp.

use std::net::Ipv4Addr;

use super::json::{Object, object};
use super::question::PARTS;
use super::table::{Mac, Section, Status, dotted, mac_text};
use crate::ber::Oid;
use crate::snmp::Error;

#[derive(Clone, Default, PartialEq)]
pub struct System {
    pub object_id: Oid,
    pub name: String,
    pub descr: String,
    /// How many interfaces it says it has; -1: it does not say.
    pub interfaces: i64,
    pub serial: String,
}

pub struct Interface {
    pub index: i64,
    pub name: String,
    pub descr: String,
    pub alias: String,
    pub kind: i64,
    pub admin: i64,
    pub oper: i64,
    /// The aggregate it belongs to; 0: none.
    pub parent: i64,
}

#[derive(Clone, Default)]
pub struct Entity {
    pub index: i64,
    pub class: i64,
    pub contained_in: i64,
    pub rel_pos: i64,
    pub name: String,
    pub descr: String,
    pub serial: String,
    pub model: String,
}

pub const CHASSIS: i64 = 3;

pub struct Member {
    pub entity: i64,
    pub number: i64,
    pub role: i64,
    pub state: i64,
}

pub struct Optic {
    pub entity: i64,
    pub name: String,
    pub dbm: f64,
    pub ok: bool,
}

/// A temperature, a fan or a power supply.
pub struct PartState {
    pub name: String,
    pub state: i64,
    pub celsius: Option<i64>,
    pub limit: i64,
}

pub struct Budget {
    pub member: i64,
    pub watts: i64,
    pub used: i64,
    pub ok: bool,
}

pub struct PoePort {
    pub member: i64,
    pub number: i64,
    pub interface: i64,
    pub status: i64,
    pub milliwatts: Option<i64>,
}

#[derive(Default)]
pub struct Parts {
    pub temperatures: Vec<PartState>,
    pub fans: Vec<PartState>,
    pub supplies: Vec<PartState>,
    pub budgets: Vec<Budget>,
    pub ports: Vec<PoePort>,
}

#[derive(Default)]
pub struct Chassis {
    pub subtype: i64,
    pub id: String,
    /// The id is a MAC other than the switch's own base address.
    pub foreign: bool,
}

#[derive(Default)]
pub struct LldpNeighbour {
    pub local_port: i64,
    pub local_port_id: String,
    pub local_port_descr: String,
    pub chassis_subtype: i64,
    pub chassis: String,
    pub port_subtype: i64,
    pub port: String,
    pub port_descr: String,
    pub name: String,
}

pub struct CdpNeighbour {
    pub interface: i64,
    pub device: String,
    pub port: String,
    pub address: String,
}

#[derive(Clone)]
pub struct Learned {
    pub mac: Mac,
    /// The VLAN, on most switches; 0: not known.
    pub fdb: i64,
    pub interface: i64,
}

pub struct ArpEntry {
    pub ip: Ipv4Addr,
    pub mac: Mac,
    pub interface: i64,
    pub kind: i64,
    pub source: &'static str,
}

pub struct Address {
    pub ip: Ipv4Addr,
    pub interface: i64,
    pub mask: String,
}

pub struct Route {
    pub hop: Ipv4Addr,
    pub interface: i64,
    pub table: &'static str,
}

pub struct Wan {
    pub addresses: Vec<Address>,
    pub address: Section,
    pub routes: Vec<Route>,
    pub cidr: Section,
    pub legacy: Section,
}

pub struct Report {
    /// Moments by our clock (`super::now`).
    pub begun: i64,
    pub system_at: Option<i64>,
    pub ticks: u64,
    pub system: System,
    pub system_section: Section,
    /// By PARTS; None: the read ended before.
    pub sections: [Option<Section>; PARTS.len()],
    pub interfaces: Vec<Interface>,
    pub entities: Vec<Entity>,
    /// Physical entity and ifIndex.
    pub aliases: Vec<(i64, i64)>,
    pub alias_status: Option<Status>,
    pub stack: Vec<Member>,
    pub ring: i64,
    pub optics: Vec<Optic>,
    pub hardware: Option<Parts>,
    pub chassis: Chassis,
    pub lldp: Vec<LldpNeighbour>,
    pub cdp: Vec<CdpNeighbour>,
    pub fdb: Vec<Learned>,
    pub status_missing: usize,
    pub not_learned: usize,
    pub arp: Vec<ArpEntry>,
    pub arp_invalid: usize,
    pub arp_interfaces: Vec<i64>,
    pub wan: Option<Wan>,
    pub error: Option<Error>,
    /// What was known of the device before does not hold any more: it
    /// restarted, or it is another one.
    pub anew: bool,
}

fn section(o: &mut Object, s: &Section) {
    o.text("status", s.status.name());
    o.num("rows", s.rows);
    o.num("parse_errors", s.parse_errors);
    o.text("error", s.error.map_or("", Error::category));
}

fn part(o: &mut Object, p: &PartState) {
    o.text("name", &p.name);
    o.num("state", p.state);
    if let Some(c) = p.celsius {
        o.num("celsius", c);
    }
    o.num("limit", p.limit);
}

impl Report {
    pub fn new(begun: i64) -> Self {
        Self {
            begun,
            system_at: None,
            ticks: 0,
            system: System::default(),
            system_section: Section::just(Status::NotRequested),
            sections: [None; PARTS.len()],
            interfaces: vec![],
            entities: vec![],
            aliases: vec![],
            alias_status: None,
            stack: vec![],
            ring: 0,
            optics: vec![],
            hardware: None,
            chassis: Chassis::default(),
            lldp: vec![],
            cdp: vec![],
            fdb: vec![],
            status_missing: 0,
            not_learned: 0,
            arp: vec![],
            arp_invalid: 0,
            arp_interfaces: vec![],
            wan: None,
            error: None,
            anew: false,
        }
    }

    /// `now`: ages say when something was, so that no clock is compared.
    pub fn write(&self, now: i64, usage: [u64; 3]) -> String {
        object(|o| {
            o.num("begun_ago", now - self.begun);
            o.flag("system_ok", self.system_at.is_some());
            if let Some(at) = self.system_at {
                o.num("system_ago", now - at);
                o.object("system", |o| self.write_system(o));
            }
            o.object("sections", |o| {
                o.object("system", |o| section(o, &self.system_section));
                for (s, (_, name)) in self.sections.iter().zip(PARTS) {
                    if let Some(s) = s {
                        o.object(name, |o| section(o, s));
                    }
                }
            });
            self.write_ports(o);
            self.write_inside(o);
            self.write_around(o);
            o.object("usage", |o| {
                o.num("requests", usage[0]);
                o.num("bytes_sent", usage[1]);
                o.num("bytes_received", usage[2]);
            });
            o.text("error", self.error.map_or("", Error::category));
            o.flag("anew", self.anew);
        })
    }

    fn write_system(&self, o: &mut Object) {
        o.text("sys_object_id", &dotted(&self.system.object_id));
        o.text("sys_name", &self.system.name);
        o.text("sys_descr", &self.system.descr);
        o.num("uptime_ticks", self.ticks);
        o.num("if_number", self.system.interfaces);
        o.text("serial", &self.system.serial);
    }

    fn write_ports(&self, o: &mut Object) {
        o.list("interfaces", &self.interfaces, |o, x| {
            o.num("if_index", x.index);
            o.text("name", &x.name);
            o.text("descr", &x.descr);
            o.text("alias", &x.alias);
            o.num("if_type", x.kind);
            o.num("admin_status", x.admin);
            o.num("oper_status", x.oper);
            o.num("lag_parent", x.parent);
        });
        if let Some(w) = &self.wan {
            o.object("wan", |o| {
                o.list("addresses", &w.addresses, |o, x| {
                    o.text("address", &x.ip.to_string());
                    o.num("if_index", x.interface);
                    o.text("mask", &x.mask);
                });
                o.object("address_section", |o| section(o, &w.address));
                o.list("routes", &w.routes, |o, x| {
                    o.text("next_hop", &x.hop.to_string());
                    o.num("if_index", x.interface);
                    o.text("table", x.table);
                });
                o.object("cidr_section", |o| section(o, &w.cidr));
                o.object("legacy_section", |o| section(o, &w.legacy));
            });
        }
    }

    fn write_inside(&self, o: &mut Object) {
        o.list("entities", &self.entities, entity);
        o.list("entity_aliases", &self.aliases, |o, x| {
            o.num("physical", x.0);
            o.num("if_index", x.1);
        });
        o.text(
            "entity_alias_status",
            self.alias_status.map_or("", Status::name),
        );
        o.list("stack", &self.stack, |o, x| {
            o.num("ent_physical_index", x.entity);
            o.num("number", x.number);
            o.num("role", x.role);
            o.num("state", x.state);
        });
        o.num("stack_ring", self.ring);
        o.list("optics", &self.optics, |o, x| {
            o.num("ent_physical_index", x.entity);
            o.text("name", &x.name);
            o.num("dbm", x.dbm);
            o.flag("ok", x.ok);
        });
        if let Some(h) = &self.hardware {
            o.object("hardware", |o| {
                o.list("temperatures", &h.temperatures, part);
                o.list("fans", &h.fans, part);
                o.list("supplies", &h.supplies, part);
                o.list("poe", &h.budgets, |o, x| {
                    o.num("member", x.member);
                    o.num("watts", x.watts);
                    o.num("used", x.used);
                    o.flag("ok", x.ok);
                });
                o.list("ports", &h.ports, |o, x| {
                    o.num("member", x.member);
                    o.num("number", x.number);
                    o.num("if_index", x.interface);
                    o.num("status", x.status);
                    if let Some(w) = x.milliwatts {
                        o.num("milliwatts", w);
                    }
                });
            });
        }
    }

    fn write_around(&self, o: &mut Object) {
        o.object("local_chassis", |o| {
            o.num("subtype", self.chassis.subtype);
            o.text("id", &self.chassis.id);
            o.flag("foreign", self.chassis.foreign);
        });
        o.list("lldp", &self.lldp, |o, x| {
            o.num("local_port_num", x.local_port);
            o.text("local_port_id", &x.local_port_id);
            o.text("local_port_desc", &x.local_port_descr);
            o.num("chassis_id_subtype", x.chassis_subtype);
            o.text("chassis_id", &x.chassis);
            o.num("port_id_subtype", x.port_subtype);
            o.text("port_id", &x.port);
            o.text("port_desc", &x.port_descr);
            o.text("sys_name", &x.name);
        });
        o.list("cdp", &self.cdp, |o, x| {
            o.num("local_if_index", x.interface);
            o.text("device_id", &x.device);
            o.text("device_port", &x.port);
            o.text("address", &x.address);
        });
        o.list("fdb", &self.fdb, |o, x| {
            o.text("mac", &mac_text(x.mac));
            o.num("fdb_id", x.fdb);
            o.num("if_index", x.interface);
        });
        o.num("fdb_status_missing", self.status_missing);
        o.num("fdb_not_learned", self.not_learned);
        o.list("arp", &self.arp, |o, x| {
            o.text("ip", &x.ip.to_string());
            o.text("mac", &mac_text(x.mac));
            o.num("if_index", x.interface);
            o.num("type", x.kind);
            o.text("source", x.source);
        });
        o.num("arp_invalid", self.arp_invalid);
        o.nums("arp_interfaces", &self.arp_interfaces);
    }
}

pub fn entity(o: &mut Object, x: &Entity) {
    o.num("index", x.index);
    o.num("class", x.class);
    o.num("contained_in", x.contained_in);
    o.num("rel_pos", x.rel_pos);
    o.text("name", &x.name);
    o.text("descr", &x.descr);
    o.text("serial", &x.serial);
    o.text("model", &x.model);
}
