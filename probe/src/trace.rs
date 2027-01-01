//! The way to one address, router by router: pings that may only go so far,
//! so that the router they end at says so. Run when somebody asks, one at a
//! time, on a thread and a socket of its own: the pings that go out all the
//! time neither wait for it nor mix with it.
//!
//! Like ping.rs the part that decides knows no socket and no clock.

use std::collections::{BTreeSet, HashMap};
use std::io;
use std::net::Ipv4Addr;

use crate::net::TraceSocket;
use crate::ping::{SECOND, Sent, checksum, round_trip};

const MS: i64 = 1_000_000;
/// No way is longer.
const MAX_HOPS: u8 = 30;
/// Every router is asked this often, and no more than once a second: many
/// answer no faster, and that would look like loss.
const ROUNDS: u8 = 5;
/// The first round finds out how long the way is, one router after the other.
const FIND_EVERY: i64 = 50 * MS;
/// After this an answer does not come any more.
const TIMEOUT: i64 = SECOND;
/// Where nothing answers any more, the next rounds look this much further.
const BEYOND: u8 = 3;
/// A router met this often sends the packets round in a circle: they are not
/// followed any further, or it and the next would answer every one of them.
const CIRCLE: usize = 3;
/// Where there are several ways of the same length, routers pick one by these
/// fields. They are the same in every packet and every run, so that two runs
/// take the same way unless the way was changed.
const ID: u16 = 0x534e;
const CHECKSUM: u16 = 0x534e;
/// An ICMP echo: 8 bytes of header, 8 of our mark, 4 of the address, 2 that
/// keep the checksum, 2 of nothing.
const SIZE: usize = 24;

/// Who answered a packet.
#[derive(Clone, Copy, Debug, PartialEq)]
enum From {
    /// A router the packet ended at.
    Hop,
    Target,
    /// Somebody who says that it goes no further.
    Refused,
}

#[derive(Clone, Copy)]
struct Packet {
    ttl: u8,
    round: u8,
    sent: Sent,
    /// Who answered, and the round trip.
    answer: Option<(u32, i64, From)>,
}

/// One run.
struct Trace {
    to: u32,
    /// Tells its packets from those of the run before.
    run: u8,
    mark: [u8; 8],
    packets: Vec<Packet>,
    /// What goes out next, and when.
    ttl: u8,
    round: u8,
    at: i64,
}

fn word(b: &[u8], i: usize) -> Option<u16> {
    Some(u16::from_be_bytes([*b.get(i)?, *b.get(i + 1)?]))
}

fn address(b: &[u8], i: usize) -> Option<u32> {
    Some(u32::from_be_bytes(b.get(i..i + 4)?.try_into().ok()?))
}

impl Trace {
    fn new(to: u32, seed: [u8; 9], now: i64) -> Self {
        let [run, mark @ ..] = seed;
        Self {
            to,
            run,
            mark,
            packets: vec![],
            ttl: 1,
            round: 0,
            at: now,
        }
    }

    fn seq(&self, ttl: u8, round: u8) -> u16 {
        u16::from_be_bytes([self.run, round << 5 | (ttl - 1)])
    }

    fn packet(&self, ttl: u8, round: u8) -> [u8; SIZE] {
        let mut b = [0; SIZE];
        b[0] = 8; // echo request
        b[2..4].copy_from_slice(&CHECKSUM.to_be_bytes());
        b[4..6].copy_from_slice(&ID.to_be_bytes());
        b[6..8].copy_from_slice(&self.seq(ttl, round).to_be_bytes());
        b[8..16].copy_from_slice(&self.mark);
        b[16..20].copy_from_slice(&self.to.to_be_bytes());
        let c = checksum(&b);
        b[20..22].copy_from_slice(&c.to_be_bytes());
        b
    }

    /// The nearest place where the way ended, or began to go in a circle.
    fn end(&self) -> Option<u8> {
        let ended = self
            .packets
            .iter()
            .filter(|p| p.answer.is_some_and(|(_, _, from)| from != From::Hop))
            .map(|p| p.ttl)
            .min();
        let mut met: HashMap<u32, BTreeSet<u8>> = HashMap::new();
        for p in &self.packets {
            if let Some((who, _, From::Hop)) = p.answer {
                met.entry(who).or_default().insert(p.ttl);
            }
        }
        let circle = met.values().filter_map(|v| v.iter().nth(CIRCLE - 1)).min();
        ended.into_iter().chain(circle.copied()).min()
    }

    /// The furthest router that answered, 0 for none.
    fn furthest(&self) -> u8 {
        let answered = self.packets.iter().filter(|p| p.answer.is_some());
        answered.map(|p| p.ttl).max().unwrap_or(0)
    }

    /// How far the packets go as far as is known.
    fn reach(&self) -> u8 {
        match self.end() {
            Some(end) => end,
            None if self.round == 0 => MAX_HOPS,
            None => (self.furthest() + BEYOND).min(MAX_HOPS),
        }
    }

    /// Whether an answer may still come that matters.
    fn waits(&self, now: i64) -> bool {
        let reach = self.reach();
        self.packets
            .iter()
            .any(|p| p.ttl <= reach && p.answer.is_none() && now - p.sent.mono < TIMEOUT)
    }

    /// The packet to send now (how far it may go, and its bytes), or when to
    /// come back; None when it is done.
    fn next(&mut self, now: i64) -> Option<Result<(u8, [u8; SIZE]), i64>> {
        loop {
            if self.round >= ROUNDS || self.ttl > self.reach() {
                // The first round tells how far the others go, so it is over
                // when its answers are here; a round takes its second.
                let first = self.round == 0;
                let last = self.round + 1 >= ROUNDS;
                if (first || last) && self.waits(now) {
                    return Some(Err(now + 10 * MS));
                }
                if last {
                    return None;
                }
                if first {
                    self.at = now;
                }
                self.round += 1;
                self.ttl = 1;
                continue;
            }
            if now < self.at {
                return Some(Err(self.at));
            }
            let (ttl, round) = (self.ttl, self.round);
            self.at = now
                + if round == 0 {
                    FIND_EVERY
                } else {
                    SECOND / i64::from(self.reach())
                };
            self.ttl += 1;
            return Some(Ok((ttl, self.packet(ttl, round))));
        }
    }

    fn sent(&mut self, ttl: u8, sent: Sent) {
        self.packets.push(Packet {
            ttl,
            round: self.round,
            sent,
            answer: None,
        });
    }

    /// Takes one packet, from its IP header on.
    fn receive(&mut self, packet: &[u8], stamp: i64, now: i64) -> Option<()> {
        let head = usize::from(packet.first()? & 15) * 4;
        let who = address(packet, 12)?;
        let b = packet.get(head..)?;
        let (seq, from) = match *b.first()? {
            0 if who == self.to && b.get(8..16)? == self.mark => (word(b, 6)?, From::Target),
            // The start of our own packet is sent back.
            what @ (3 | 11) => {
                let inner = b.get(8..)?;
                let head = usize::from(inner.first()? & 15) * 4;
                let ours = inner.get(head..)?;
                if *inner.get(9)? != 1
                    || address(inner, 16)? != self.to
                    || *ours.first()? != 8
                    || word(ours, 4)? != ID
                {
                    return None;
                }
                let from = if what == 11 { From::Hop } else { From::Refused };
                (word(ours, 6)?, from)
            }
            _ => return None,
        };
        let p = self
            .packets
            .iter()
            .position(|p| self.seq(p.ttl, p.round) == seq && p.answer.is_none())?;
        let p = &mut self.packets[p];
        let took = round_trip(p.sent, stamp, now);
        if took < TIMEOUT {
            p.answer = Some((who, took, from));
        }
        Some(())
    }

    /// "HOP ADDRESS MILLISECONDS WHO" to a packet, in the order of the way.
    fn told(mut self) -> String {
        let end = self.end().unwrap_or((self.furthest() + 1).min(MAX_HOPS));
        self.packets.retain(|p| p.ttl <= end);
        self.packets.sort_by_key(|p| (p.ttl, p.round));
        let line = |p: &Packet| match p.answer {
            None => format!("{} - - -\n", p.ttl),
            Some((who, took, from)) => {
                let what = match from {
                    From::Hop => "hop",
                    From::Target => "target",
                    From::Refused => "refused",
                };
                let ms = took as f64 / 1e6;
                format!("{} {} {ms:.3} {what}\n", p.ttl, Ipv4Addr::from(who))
            }
        };
        self.packets.iter().map(line).collect()
    }
}

/// Finds the way to an address. It takes some seconds, eight at most.
pub fn run(to: u32, mut net: TraceSocket, seed: [u8; 9]) -> io::Result<String> {
    let mut t = Trace::new(to, seed, crate::net::mono());
    while let Some(next) = t.next(crate::net::mono()) {
        match next {
            // One the system does not send gets no answer either.
            Ok((ttl, packet)) => {
                let sent = net.send(ttl, &packet, to)?;
                t.sent(ttl, sent);
            }
            Err(at) => net.wait(at)?,
        }
        while let Some((packet, stamp)) = net.recv() {
            t.receive(packet, stamp, crate::net::mono());
        }
    }
    Ok(t.told())
}

#[cfg(test)]
mod tests {
    use super::*;

    const TARGET: u32 = 0xcb00_7105; // 203.0.113.5
    const US: u32 = 0x0a00_0001;

    fn router(n: u8) -> u32 {
        0x0a01_0000 | u32::from(n)
    }

    /// What router n answers with: the packet as it got it, cut to what the
    /// oldest routers send back.
    fn exceeded(from: u32, what: u8, to: u32, b: &[u8]) -> Vec<u8> {
        let mut r = vec![0; 28];
        r[0] = 0x45;
        r[12..16].copy_from_slice(&from.to_be_bytes());
        r[20] = what;
        let mut inner = vec![0; 20];
        inner[0] = 0x45;
        inner[9] = 1;
        inner[12..16].copy_from_slice(&US.to_be_bytes());
        inner[16..20].copy_from_slice(&to.to_be_bytes());
        inner.extend_from_slice(&b[..8]);
        r.extend(inner);
        r
    }

    fn echo(from: u32, b: &[u8]) -> Vec<u8> {
        let mut r = vec![0; 20];
        r[0] = 0x45;
        r[12..16].copy_from_slice(&from.to_be_bytes());
        r.extend_from_slice(b);
        r[20] = 0;
        r
    }

    struct Sim {
        out: String,
        /// When each packet went, and how far.
        sent: Vec<(i64, u8)>,
        took: i64,
    }

    /// Runs one trace over a network that says what answers packet number n
    /// (from 1) of a hop, after how long.
    fn sim(net: impl Fn(u8, u32, &[u8]) -> Option<(i64, Vec<u8>)>) -> Sim {
        let begun = 5 * SECOND;
        let mut now = begun;
        let mut t = Trace::new(TARGET, [7; 9], now);
        let mut back: Vec<(i64, Vec<u8>)> = vec![];
        let mut sent: Vec<(i64, u8)> = vec![];
        loop {
            match t.next(now) {
                None => break,
                Some(Ok((ttl, b))) => {
                    assert_eq!(checksum(&b), 0);
                    assert_eq!((word(&b, 2), word(&b, 4)), (Some(CHECKSUM), Some(ID)));
                    sent.push((now, ttl));
                    let n = sent.iter().filter(|(_, x)| *x == ttl).count() as u32;
                    t.sent(
                        ttl,
                        Sent {
                            real: now,
                            mono: now,
                        },
                    );
                    if let Some((after, r)) = net(ttl, n, &b) {
                        back.push((now + after, r));
                    }
                }
                Some(Err(at)) => {
                    assert!(at > now);
                    now += MS;
                }
            }
            back.retain(|(at, r)| {
                if *at <= now {
                    t.receive(r, *at, now);
                }
                *at > now
            });
        }
        Sim {
            out: t.told(),
            sent,
            took: now - begun,
        }
    }

    /// A network of so many routers before the target.
    fn way(routers: u8, ttl: u8, b: &[u8]) -> (i64, Vec<u8>) {
        if ttl > routers {
            return (20 * MS, echo(TARGET, b));
        }
        let r = exceeded(router(ttl), 11, TARGET, b);
        (i64::from(ttl) * MS, r)
    }

    fn at(s: &Sim, hop: u8) -> Vec<&str> {
        let hop = format!("{hop} ");
        s.out.lines().filter(|l| l.starts_with(&hop)).collect()
    }

    #[test]
    fn the_way_to_a_target() {
        // Router 3 never answers, router 2 not every time.
        let s = sim(|ttl, n, b| (ttl != 3 && (ttl, n) != (2, 4)).then(|| way(4, ttl, b)));
        // The very bytes the Go side is tested with.
        assert_eq!(s.out, include_str!("../../fixtures/probe/trace.txt"));
        assert!(s.took < 7 * SECOND, "{}", s.took);
        // Little goes to the target beyond its own five, and every router is
        // asked once a second.
        assert!(s.sent.len() <= 26, "{}", s.sent.len());
        for hop in 1..=5 {
            let v: Vec<i64> = s.sent.iter().filter(|p| p.1 == hop).map(|p| p.0).collect();
            assert!(v[1..].windows(2).all(|w| w[1] - w[0] >= 990 * MS), "{v:?}");
            assert!(v[1] - v[0] >= 200 * MS, "{v:?}");
        }
    }

    #[test]
    fn a_target_that_does_not_answer() {
        let s = sim(|ttl, _, b| (ttl <= 6).then(|| way(6, ttl, b)));
        assert_eq!(at(&s, 6), vec!["6 10.1.0.6 6.000 hop"; 5]);
        // One line of silence says that it goes on unseen.
        assert_eq!(at(&s, 7), vec!["7 - - -"; 5]);
        assert_eq!(at(&s, 8), [] as [&str; 0]);
        assert!(s.took <= 8 * SECOND, "{}", s.took);
        assert_eq!(s.sent.len(), 30 + 4 * 9);
        let none = sim(|_, _, _| None);
        assert_eq!(none.out, "1 - - -\n".repeat(5));
        assert!(none.took <= 8 * SECOND);
    }

    #[test]
    fn a_router_that_knows_no_way_on() {
        let s = sim(|ttl, _, b| {
            let refused = || (3 * MS, exceeded(router(3), 3, TARGET, b));
            Some(if ttl >= 3 { refused() } else { way(9, ttl, b) })
        });
        assert_eq!(at(&s, 3), vec!["3 10.1.0.3 3.000 refused"; 5]);
        assert_eq!(at(&s, 4), [] as [&str; 0]);
    }

    /// Two routers that send it to each other: each answers some ten, not
    /// seventy.
    #[test]
    fn a_circle() {
        let s = sim(|ttl, _, b| {
            let who = router(if ttl < 3 { ttl } else { 3 + ttl % 2 });
            Some((3 * MS, exceeded(who, 11, TARGET, b)))
        });
        assert_eq!(s.out.lines().last(), Some("7 10.1.0.4 3.000 hop"));
        assert!(s.sent.len() <= 7 * 5 + 1, "{}", s.sent.len());
    }

    /// Too late, somebody else's, cut short, or of the run before.
    #[test]
    fn answers_that_do_not_count() {
        let late = sim(|ttl, _, b| Some((1100 * MS, way(2, ttl, b).1)));
        assert_eq!(late.out, "1 - - -\n".repeat(5));
        let mut t = Trace::new(TARGET, [7; 9], 0);
        let b = t.packet(1, 0);
        t.sent(1, Sent::default());
        let old = Trace::new(TARGET, [6; 9], 0).packet(1, 0);
        for r in [
            vec![],
            vec![0x45; 9],
            vec![0xff; 60],
            echo(router(1), &b),
            echo(TARGET, &old),
            exceeded(router(1), 11, router(9), &b),
            exceeded(router(1), 11, TARGET, &old),
            exceeded(router(1), 5, TARGET, &b),
            exceeded(router(1), 11, TARGET, &b)[..50].to_vec(),
        ] {
            t.receive(&r, 0, MS);
            assert!(t.packets[0].answer.is_none(), "{r:?}");
        }
        t.receive(&exceeded(router(1), 11, TARGET, &b), 0, MS);
        assert!(t.packets[0].answer.is_some());
    }
}
