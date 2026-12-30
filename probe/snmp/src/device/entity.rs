//! What a switch is made of: ENTITY-MIB with the serials, which interface is
//! which part, and the members of a stack.

use super::json::object;
use super::question::Part;
use super::report::{CHASSIS, Entity, Member, entity as write_entity};
use super::table::{Section, Status, Table, cell, exists, int, single, text};
use super::{GENTLE, HOLD, Reader, held, instance, mib, usage};
use crate::ber::Value;
use crate::snmp::Session;

#[derive(Default)]
pub struct Memo {
    pub at: Option<i64>,
    changed: u64,
    rows: Vec<Entity>,
    aliases: Vec<(i64, i64)>,
    alias_status: Option<Status>,
}

impl Reader<'_, '_> {
    /// The tables are read again when entLastChangeTime moved, a chassis
    /// answers with another serial, or after HOLD. The serials are asked for
    /// each time: another box has to be noticed at once.
    pub(super) fn entity(&mut self) {
        let known: Vec<(i64, String)> = if held(self.m.entity.at, self.at, HOLD) {
            let all = self.m.entity.rows.iter();
            all.filter(|e| e.class == CHASSIS)
                .map(|e| (e.index, e.serial.clone()))
                .collect()
        } else {
            vec![]
        };
        let mut names = vec![mib::ENT_LAST_CHANGE.to_vec()];
        names.extend(known.iter().map(|c| instance(mib::ENT_SERIAL, c.0)));
        let v = match self.s.get(&names) {
            Ok(v) => v,
            Err(e) => return self.finish(Part::Entity, Section::failed(e)),
        };
        if !exists(&v[0]) {
            return self.finish(Part::Entity, Section::just(Status::Unsupported));
        }
        let changed = match v[0] {
            Value::Ticks(n) => Some(n),
            _ => None,
        };
        if !known.is_empty()
            && changed == Some(self.m.entity.changed)
            && known.iter().zip(&v[1..]).all(|(c, v)| text(Some(v)) == c.1)
        {
            let m = &self.m.entity;
            self.r.entities.clone_from(&m.rows);
            self.r.aliases.clone_from(&m.aliases);
            self.r.alias_status = m.alias_status;
            return self.finish(Part::Entity, Section::complete(self.r.entities.len()));
        }
        self.m.entity.at = None;
        self.m.sensors.at = None;
        let was = self.s.gentle(GENTLE);
        self.all_entities();
        self.s.usual(was);
        // Only what was read whole is remembered.
        if let Some(n) = changed
            && self.section(Part::Entity).status == Status::Complete
            && self.r.alias_status.is_some_and(Status::usable)
        {
            self.m.entity = Memo {
                at: Some(self.at),
                changed: n,
                rows: self.r.entities.clone(),
                aliases: self.r.aliases.clone(),
                alias_status: self.r.alias_status,
            };
        }
    }

    fn all_entities(&mut self) {
        let cols = [
            mib::ENT_DESCR,
            mib::ENT_CONTAINED,
            mib::ENT_CLASS,
            mib::ENT_REL_POS,
            mib::ENT_NAME,
            mib::ENT_SERIAL,
            mib::ENT_MODEL,
        ];
        let t = Table::read(self.s, &cols, 0);
        let mut bad = 0;
        for (i, row) in &t.rows {
            let (Some(index), Some(class)) = (single(i), int(cell(row, 2))) else {
                bad += 1;
                continue;
            };
            self.r.entities.push(Entity {
                index,
                class,
                contained_in: int(cell(row, 1)).unwrap_or(0),
                rel_pos: int(cell(row, 3)).unwrap_or(0),
                name: text(cell(row, 4)),
                descr: text(cell(row, 0)),
                serial: text(cell(row, 5)),
                model: text(cell(row, 6)),
            });
        }
        let s = t.section(self.r.entities.len(), bad);
        self.finish(Part::Entity, s);
        if s.status.usable() {
            self.aliases();
        }
    }

    /// Which interface a part is. Its status stays apart: without it nothing
    /// is placed on hardware, but the parts are known all the same.
    fn aliases(&mut self) {
        let t = Table::read(self.s, &[mib::ENT_ALIAS], 0);
        let mut status = t.status;
        for (i, row) in &t.rows {
            let (&[part, _], Some(Value::Object(o))) = (i.as_slice(), cell(row, 0)) else {
                continue;
            };
            let Some(tail) = o.strip_prefix(mib::IF_INDEX).filter(|t| !t.is_empty()) else {
                continue; // stands for something else than an interface
            };
            match (tail, i64::from(part)) {
                (&[n], p) if n > 0 && (1..1 << 31).contains(&p) => {
                    self.r.aliases.push((p, n.into()));
                }
                _ if status == Status::Complete => status = Status::ParseError,
                _ => {}
            }
        }
        self.r.alias_status = Some(status);
    }

    pub(super) fn stack(&mut self) {
        let Some(v) = self.probe(Part::Stack, &[mib::STACK_RING]) else {
            return;
        };
        self.r.ring = int(v.first()).filter(|n| (1..=2).contains(n)).unwrap_or(0);
        let cols = [mib::STACK_NUMBER, mib::STACK_ROLE, mib::STACK_STATE];
        let t = Table::read(self.s, &cols, 0);
        let mut bad = 0;
        for (i, row) in &t.rows {
            let number = int(cell(row, 0)).filter(|n| (1..=16).contains(n));
            let (Some(entity), Some(number), Some(role)) = (single(i), number, int(cell(row, 1)))
            else {
                bad += 1;
                continue;
            };
            self.r.stack.push(Member {
                entity,
                number,
                role,
                state: int(cell(row, 2)).unwrap_or(0),
            });
        }
        self.finish(Part::Stack, t.section(self.r.stack.len(), bad));
    }
}

/// Bounds the read of the model alone.
const MAX_MODEL_ROWS: usize = 2000;

/// The three columns that name the model, for a device whose ENTITY-MIB was
/// not read.
pub fn model(s: &mut Session) -> String {
    let was = s.gentle(GENTLE);
    let cols = [mib::ENT_CLASS, mib::ENT_MODEL, mib::ENT_CONTAINED];
    let t = Table::read(s, &cols, MAX_MODEL_ROWS);
    s.usual(was);
    let all: Vec<Entity> = t
        .rows
        .iter()
        .map(|(i, row)| Entity {
            index: single(i).unwrap_or(0),
            class: int(cell(row, 0)).unwrap_or(0),
            contained_in: int(cell(row, 2)).unwrap_or(-1),
            model: text(cell(row, 1)),
            ..Entity::default()
        })
        .collect();
    object(|o| {
        o.list("entities", &all, write_entity);
        usage(o, s);
    })
}
