//! What is pinged when, and what the answers say. It knows no socket and no
//! clock of its own, so the tests run minutes in no time.
//!
//! The *listed* pings go out several times a second to the addresses Somnus
//! lists, and how much of them is lost is told. An *asked* one is sent when
//! Prometheus asks and answers that one question. To a listed address it is
//! one of the listed pings, sent in the place of the next: the round trip and
//! the loss are of the same pings, and asking sends no more of them.

use std::cmp::Reverse;
use std::collections::{BinaryHeap, HashMap};

pub const SECOND: i64 = 1_000_000_000;
const MS: i64 = 1_000_000;

/// After this an unanswered ping is lost.
pub const TIMEOUT: i64 = SECOND;
/// The loss is told over this time.
const WINDOW: i64 = 10 * SECOND;
/// An address that answers nothing is pinged once a second: a router should
/// not search for an absent host many times a second. The first answer brings
/// the full rate back.
const QUIET_AFTER: u32 = 10;
const QUIET_EVERY: i64 = SECOND;
/// Results in the window before there is a loss at all.
const MIN_RESULTS: u32 = 5;
pub const MIN_EVERY: i64 = 100 * MS;
pub const MAX_EVERY: i64 = 10 * SECOND;
/// The list is dropped when Somnus did not repeat it for this long.
const LEASE: i64 = 30 * SECOND;
/// Holds more pings than the window has at the highest rate.
const RING: usize = 128;
/// Every ping goes out a random moment later than its turn, up to this much.
/// Many switches answer pings only every 10 ms or so. Asked at an even pace,
/// the pace and that rhythm drift past each other, and the round trip seems
/// to climb for minutes and fall back, when nothing changes at all.
const SPREAD: i64 = 50 * MS;
/// An ICMP echo: 8 bytes of header, 8 of our mark, 4 of the address.
const SIZE: usize = 20;

/// When a packet went out, by both clocks.
#[derive(Clone, Copy, Default)]
pub struct Sent {
    pub real: i64,
    pub mono: i64,
}

/// What became of a packet that was to go out.
#[derive(Clone, Copy, PartialEq)]
pub enum Fate {
    Gone,
    /// The system knows no way to the address: nothing answers there.
    Refused,
    /// The server had no room for it. That says nothing about the address.
    Kept,
}

pub trait Wire {
    fn send(&mut self, packet: &[u8], to: u32) -> (Sent, Fate);
}

#[derive(Clone, Copy, Default, PartialEq)]
enum State {
    #[default]
    None,
    Waiting,
    Answered,
    Lost,
}

#[derive(Clone, Copy, Default)]
struct Listed {
    sent: Sent,
    /// The spacing it was sent with: the time it stands for.
    every: i64,
    state: State,
    /// How many were lost in a row up to this one, itself included.
    run: u32,
}

struct Target {
    every: i64,
    /// Whose turn it is by an even pace, and when it really goes.
    turn: i64,
    next: i64,
    seq: u16,
    /// The oldest ping that may still be answered.
    open: u16,
    pings: [Listed; RING],
    /// Pings lost since the last answer.
    row: u32,
    /// The same in the order they were sent, whatever answered meanwhile.
    run: u32,
    since: i64,
    last_lost: Option<i64>,
    covered: i64,
    lost: i64,
}

/// What the listed pings to one address say.
#[derive(Debug, PartialEq)]
pub struct Loss {
    pub ip: u32,
    /// Nanoseconds covered since the address was listed, and those lost.
    pub covered: i64,
    pub lost: i64,
    /// The fraction lost in the last ten seconds, once there are results.
    pub recent: Option<f64>,
    /// Nothing was lost for the ten seconds, and it is listed that long.
    pub clean: bool,
    /// How many of the newest pings were lost, up to the last answer.
    pub row: u32,
    /// The most lost in a row, of the rows that reach into the ten seconds.
    pub most: u32,
}

/// A ping on its way: to whom, and its ICMP id and number.
type Key = (u32, u16, u16);

struct Ask<T> {
    sent: Sent,
    until: i64,
    who: T,
}

/// A question that waits for its random moment.
struct Later<T> {
    at: i64,
    ip: u32,
    timeout: i64,
    who: T,
}

/// Evenly spread numbers (xorshift): nothing here has to be secret.
struct Dice(u64);

impl Dice {
    fn below(&mut self, n: i64) -> i64 {
        self.0 ^= self.0 << 13;
        self.0 ^= self.0 >> 7;
        self.0 ^= self.0 << 17;
        ((self.0 >> 11) % n as u64) as i64
    }
}

/// Why there is no round trip.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Miss {
    Silent,
    /// The ping never went out.
    Unsent,
}

/// The answer to a question: the round trip, or why there is none.
pub type Done<T> = (T, Result<i64, Miss>);

pub struct Pinger<T> {
    /// ICMP ids of the pings to listed addresses and to others, and the mark
    /// of both.
    ids: [u16; 2],
    mark: [u8; 8],
    targets: HashMap<u32, Target>,
    due: BinaryHeap<Reverse<(i64, u32)>>,
    listed_until: i64,
    dice: Dice,
    later: Vec<Later<T>>,
    asks: HashMap<Key, Ask<T>>,
    asks_end: BinaryHeap<Reverse<(i64, Key)>>,
    ask_seq: u16,
    pub sent: u64,
    pub answered: u64,
}

pub fn checksum(b: &[u8]) -> u16 {
    let mut s: u32 = b
        .as_chunks::<2>()
        .0
        .iter()
        .map(|&c| u32::from(u16::from_be_bytes(c)))
        .sum();
    while s >> 16 > 0 {
        s = (s & 0xffff) + (s >> 16);
    }
    !(s as u16)
}

/// The round trip by the kernel's time of arrival, unless the wall clock was
/// set meanwhile: then by our own clock.
pub fn round_trip(sent: Sent, stamp: i64, now: i64) -> i64 {
    let most = now - sent.mono;
    let by_kernel = stamp - sent.real;
    if stamp == 0 || by_kernel < 0 || by_kernel > most + MS {
        most
    } else {
        by_kernel
    }
}

impl Target {
    /// The spacing of its pings as things are.
    fn pace(&self) -> i64 {
        if self.row >= QUIET_AFTER {
            self.every.max(QUIET_EVERY)
        } else {
            self.every
        }
    }

    fn expire(&mut self, now: i64) {
        while self.open != self.seq.wrapping_add(1) {
            let p = &mut self.pings[usize::from(self.open) % RING];
            match p.state {
                State::Waiting => {
                    if now - p.sent.mono <= TIMEOUT {
                        return;
                    }
                    self.run += 1;
                    p.state = State::Lost;
                    p.run = self.run;
                    self.covered += p.every;
                    self.lost += p.every;
                    self.last_lost = Some(p.sent.mono);
                    self.row += 1;
                }
                State::Answered => self.run = 0,
                State::None | State::Lost => {}
            }
            self.open = self.open.wrapping_add(1);
        }
    }

    fn loss(&self, ip: u32, now: i64) -> Loss {
        let (mut n, mut all, mut lost, mut most) = (0, 0, 0, 0);
        for p in &self.pings {
            if matches!(p.state, State::Answered | State::Lost) && now - p.sent.mono <= WINDOW {
                n += 1;
                all += p.every;
                if p.state == State::Lost {
                    lost += p.every;
                    most = most.max(p.run);
                }
            }
        }
        let long = |t: i64| now - t > WINDOW;
        Loss {
            ip,
            covered: self.covered,
            lost: self.lost,
            recent: (n >= MIN_RESULTS).then(|| lost as f64 / all as f64),
            clean: self.last_lost.is_none_or(long) && long(self.since),
            row: self.row,
            most,
        }
    }
}

impl<T> Pinger<T> {
    pub fn new(seed: [u8; 10]) -> Self {
        let [a, b, mark @ ..] = seed;
        let id = u16::from_be_bytes([a, b]);
        Self {
            ids: [id, id.wrapping_add(1)],
            mark,
            targets: HashMap::new(),
            due: BinaryHeap::new(),
            listed_until: 0,
            dice: Dice(u64::from_be_bytes(mark) | 1),
            later: Vec::new(),
            asks: HashMap::new(),
            asks_end: BinaryHeap::new(),
            ask_seq: 0,
            sent: 0,
            answered: 0,
        }
    }

    pub fn listed(&self) -> usize {
        self.targets.len()
    }

    fn packet(&self, id: u16, seq: u16, ip: u32) -> [u8; SIZE] {
        let mut b = [0; SIZE];
        b[0] = 8; // echo request
        b[4..6].copy_from_slice(&id.to_be_bytes());
        b[6..8].copy_from_slice(&seq.to_be_bytes());
        b[8..16].copy_from_slice(&self.mark);
        b[16..].copy_from_slice(&ip.to_be_bytes());
        let c = checksum(&b);
        b[2..4].copy_from_slice(&c.to_be_bytes());
        b
    }

    /// Replaces the listed addresses with the spacing of their pings (ns).
    /// One that stays keeps its totals.
    pub fn list(&mut self, want: &HashMap<u32, i64>, now: i64) {
        self.listed_until = now + LEASE;
        self.targets.retain(|ip, _| want.contains_key(ip));
        for (&ip, &every) in want {
            let every = every.clamp(MIN_EVERY, MAX_EVERY);
            if let Some(t) = self.targets.get_mut(&ip) {
                t.every = every;
                continue;
            }
            // Not all at once.
            let turn = now + i64::from(ip.wrapping_mul(2_654_435_761) % 500) * MS;
            let next = turn + self.dice.below(SPREAD);
            self.targets.insert(
                ip,
                Target {
                    every,
                    turn,
                    next,
                    seq: 0,
                    open: 1,
                    pings: [Listed::default(); RING],
                    row: 0,
                    run: 0,
                    since: next,
                    last_lost: None,
                    covered: 0,
                    lost: 0,
                },
            );
            self.due.push(Reverse((next, ip)));
        }
    }

    /// The loss of every listed address, by address.
    pub fn losses(&mut self, now: i64) -> Vec<Loss> {
        let mut v: Vec<Loss> = self
            .targets
            .iter_mut()
            .map(|(&ip, t)| {
                t.expire(now);
                t.loss(ip, now)
            })
            .collect();
        v.sort_unstable_by_key(|l| l.ip);
        v
    }

    /// Pings ip once, a random moment from now. The answer comes from `tick`
    /// or `receive`.
    pub fn ask(&mut self, ip: u32, timeout: i64, who: T, now: i64) {
        let at = now + self.dice.below(SPREAD);
        self.later.push(Later {
            at,
            ip,
            timeout,
            who,
        });
    }

    /// Sends the next listed ping to an address: its number, and what became
    /// of it.
    fn send_listed(&mut self, ip: u32, wire: &mut impl Wire) -> Option<(u16, Sent, Fate)> {
        let t = self.targets.get_mut(&ip)?;
        t.seq = t.seq.wrapping_add(1);
        let (seq, every) = (t.seq, t.pace());
        // A ping the system refuses (no route, no neighbour) got no answer
        // either: it runs into its timeout like any other. One that never went
        // out counts for nothing.
        let (sent, fate) = wire.send(&self.packet(self.ids[0], seq, ip), ip);
        let state = if fate == Fate::Kept {
            State::None
        } else {
            self.sent += 1;
            State::Waiting
        };
        self.targets.get_mut(&ip)?.pings[usize::from(seq) % RING] = Listed {
            sent,
            every,
            state,
            run: 0,
        };
        Some((seq, sent, fate))
    }

    /// Sends the ping of a question; the answer is here already when the
    /// packet could not go out.
    fn send_asked(&mut self, l: Later<T>, now: i64, wire: &mut impl Wire) -> Option<Done<T>> {
        let listed = self.targets.get_mut(&l.ip).map(|t| {
            t.expire(now);
            let every = t.pace();
            // It takes the turn of the next one. That has none left to give
            // when questions come faster than the listed pings.
            if t.turn - now <= every {
                t.turn += every;
                t.next = t.turn + self.dice.below(SPREAD);
                self.due.push(Reverse((t.next, l.ip)));
            }
        });
        let (key, sent, fate) = if listed.is_some() {
            let (seq, sent, fate) = self.send_listed(l.ip, wire)?;
            ((l.ip, self.ids[0], seq), sent, fate)
        } else {
            self.ask_seq = self.ask_seq.wrapping_add(1);
            let (id, seq) = (self.ids[1], self.ask_seq);
            let (sent, fate) = wire.send(&self.packet(id, seq, l.ip), l.ip);
            self.sent += u64::from(fate != Fate::Kept);
            ((l.ip, id, seq), sent, fate)
        };
        match fate {
            Fate::Gone => {}
            Fate::Refused => return Some((l.who, Err(Miss::Silent))),
            Fate::Kept => return Some((l.who, Err(Miss::Unsent))),
        }
        let until = sent.mono + l.timeout.min(TIMEOUT);
        self.asks_end.push(Reverse((until, key)));
        let ask = Ask {
            sent,
            until,
            who: l.who,
        };
        // 65 536 pings later the number comes again: long over.
        self.asks
            .insert(key, ask)
            .map(|old| (old.who, Err(Miss::Silent)))
    }

    /// Sends what is due, ends the questions whose time is up, and returns
    /// when to come back.
    pub fn tick(&mut self, now: i64, wire: &mut impl Wire, done: &mut Vec<Done<T>>) -> i64 {
        if !self.targets.is_empty() && now > self.listed_until {
            self.targets.clear();
        }
        let mut next = now + SECOND;
        while let Some(&Reverse((at, ip))) = self.due.peek() {
            if at > now {
                next = next.min(at);
                break;
            }
            self.due.pop();
            match self.targets.get_mut(&ip) {
                Some(t) if t.next == at => {
                    t.expire(now);
                    // On from its turn, unless we were held up.
                    let every = t.pace();
                    t.turn += every;
                    if t.turn < now {
                        t.turn = now + every;
                    }
                    t.next = t.turn + self.dice.below(SPREAD);
                    self.due.push(Reverse((t.next, ip)));
                }
                // Left behind by an address that went, sped up or was asked.
                _ => continue,
            }
            self.send_listed(ip, wire);
        }
        let mut i = 0;
        while let Some(l) = self.later.get(i) {
            if l.at > now {
                next = next.min(l.at);
                i += 1;
            } else {
                let l = self.later.swap_remove(i);
                done.extend(self.send_asked(l, now, wire));
            }
        }
        while let Some(&Reverse((until, key))) = self.asks_end.peek() {
            if until > now {
                next = next.min(until);
                break;
            }
            self.asks_end.pop();
            if self.asks.get(&key).is_some_and(|a| a.until == until)
                && let Some(a) = self.asks.remove(&key)
            {
                done.push((a.who, Err(Miss::Silent)));
            }
        }
        next
    }

    /// Takes one packet, from its IP header on, and the kernel's time of its
    /// arrival (0: unknown).
    pub fn receive(&mut self, packet: &[u8], stamp: i64, now: i64) -> Option<Done<T>> {
        let head = usize::from(packet.first()? & 15) * 4;
        if head < 20 || packet.len() != head + SIZE {
            return None;
        }
        let (h, b) = packet.split_at(head);
        let word = |b: &[u8], i: usize| u16::from_be_bytes([b[i], b[i + 1]]);
        if b[0] != 0 || b[8..16] != self.mark || b[16..20] != h[12..16] {
            return None; // not ours, or another host answers
        }
        let ip = u32::from_be_bytes([h[12], h[13], h[14], h[15]]);
        let (id, seq) = (word(b, 4), word(b, 6));
        let key = (ip, id, seq);
        let done = match self.asks.get(&key) {
            // Later than that `tick` ends it.
            Some(a) if round_trip(a.sent, stamp, now) <= a.until - a.sent.mono => {
                let took = round_trip(a.sent, stamp, now);
                self.asks.remove(&key).map(|a| (a.who, Ok(took)))
            }
            _ => None,
        };
        if id == self.ids[0] {
            self.answer_listed(ip, seq, stamp, now);
        } else {
            self.answered += u64::from(done.is_some());
        }
        done
    }

    fn answer_listed(&mut self, ip: u32, seq: u16, stamp: i64, now: i64) {
        let Some(t) = self.targets.get_mut(&ip) else {
            return;
        };
        let p = &mut t.pings[usize::from(seq) % RING];
        if usize::from(t.seq.wrapping_sub(seq)) >= RING
            || p.state != State::Waiting
            || round_trip(p.sent, stamp, now) > TIMEOUT
        {
            return;
        }
        p.state = State::Answered;
        t.covered += p.every;
        self.answered += 1;
        if t.row >= QUIET_AFTER {
            (t.turn, t.next) = (now, now);
            self.due.push(Reverse((now, ip)));
        }
        t.row = 0;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const SEAT: u32 = 0x0a0a_010b;
    const SWITCH: u32 = 0x0a00_0001;

    /// A network that answers after `delay` what `drop` lets through. Its wall
    /// clock is `ahead` of the other one.
    struct Net {
        now: i64,
        ahead: i64,
        delay: i64,
        drop: Box<dyn Fn(u32, u32) -> bool>,
        sent: HashMap<u32, u32>,
        back: Vec<(i64, Vec<u8>)>,
        fate: Fate,
    }

    impl Wire for Net {
        fn send(&mut self, b: &[u8], to: u32) -> (Sent, Fate) {
            assert_eq!(checksum(b), 0);
            let n = self.sent.entry(to).or_default();
            *n += 1;
            let sent = Sent {
                real: self.now + self.ahead,
                mono: self.now,
            };
            if self.fate != Fate::Gone {
                return (sent, self.fate);
            }
            if !(self.drop)(to, *n) {
                self.back.push((self.now + self.delay, reply(b, to)));
            }
            (sent, Fate::Gone)
        }
    }

    fn reply(b: &[u8], from: u32) -> Vec<u8> {
        let mut r = vec![0; 20];
        r[0] = 0x45;
        r[12..16].copy_from_slice(&from.to_be_bytes());
        r.extend_from_slice(b);
        r[20] = 0;
        r
    }

    struct Sim {
        p: Pinger<&'static str>,
        net: Net,
        done: Vec<Done<&'static str>>,
        /// How long the program is late in reading its packets.
        late: i64,
        want: HashMap<u32, i64>,
    }

    impl Sim {
        fn new() -> Self {
            Self {
                p: Pinger::new([7; 10]),
                net: Net {
                    now: 5 * SECOND,
                    ahead: 1_700_000_000 * SECOND,
                    delay: 3 * MS,
                    drop: Box::new(|_, _| false),
                    sent: HashMap::new(),
                    back: vec![],
                    fate: Fate::Gone,
                },
                done: vec![],
                late: 0,
                want: HashMap::new(),
            }
        }

        fn want(&mut self, w: &[(u32, i64)]) {
            self.want = w.iter().map(|&(ip, ms)| (ip, ms * MS)).collect();
            self.p.list(&self.want, self.net.now);
        }

        fn run(&mut self, ns: i64) {
            let end = self.net.now + ns;
            while self.net.now < end {
                // Somnus repeats its list.
                if self.net.now % SECOND == 0 && !self.want.is_empty() {
                    self.p.list(&self.want, self.net.now);
                }
                self.step();
            }
        }

        fn step(&mut self) {
            self.net.now += MS;
            let now = self.net.now;
            self.p.tick(now, &mut self.net, &mut self.done);
            let (here, rest) = std::mem::take(&mut self.net.back)
                .into_iter()
                .partition(|(at, _)| at + self.late <= now);
            self.net.back = rest;
            for (at, b) in here {
                self.done
                    .extend(self.p.receive(&b, at + self.net.ahead, now));
            }
        }

        fn count(&self, ip: u32) -> u32 {
            self.net.sent.get(&ip).copied().unwrap_or(0)
        }

        fn loss(&mut self, ip: u32) -> Option<Loss> {
            self.p.losses(self.net.now).into_iter().find(|l| l.ip == ip)
        }

        fn percent(&mut self, ip: u32) -> i64 {
            (self.loss(ip).unwrap().recent.unwrap() * 100.0).round() as i64
        }
    }

    #[test]
    fn one_lost_ping() {
        let mut s = Sim::new();
        s.want(&[(SEAT, 200), (SWITCH, 500)]);
        assert_eq!(s.loss(SEAT).unwrap().recent, None);
        s.run(20 * SECOND);
        assert!((95..=101).contains(&s.count(SEAT)), "{}", s.count(SEAT));
        assert!((37..=41).contains(&s.count(SWITCH)));
        assert_eq!((s.percent(SEAT), s.percent(SWITCH)), (0, 0));
        let (a, b) = (s.count(SEAT) + 1, s.count(SWITCH) + 1);
        s.net.drop = Box::new(move |ip, n| n == if ip == SEAT { a } else { b });
        s.run(3 * SECOND);
        assert_eq!((s.percent(SEAT), s.percent(SWITCH)), (2, 5));
        assert_eq!(s.loss(SEAT).unwrap().row, 0);
        assert!(!s.loss(SEAT).unwrap().clean);
        // The figure is back at 0 and the word on it with it.
        s.run(9 * SECOND);
        assert_eq!((s.percent(SEAT), s.percent(SWITCH)), (0, 0));
        assert!(s.loss(SEAT).unwrap().clean);
    }

    /// A cable out for half a minute: 100 %, and from the moment it is back
    /// the figure falls step by step to 0 within some ten seconds. Meanwhile
    /// the absent host is asked for once a second only.
    #[test]
    fn outage_and_recovery() {
        let mut s = Sim::new();
        s.want(&[(SEAT, 200)]);
        s.run(20 * SECOND);
        s.net.drop = Box::new(|_, _| true);
        // Told within some two seconds, long before the loss says 100 %.
        s.run(2300 * MS);
        assert!(s.loss(SEAT).unwrap().row >= 5);
        s.run(10_700 * MS);
        assert_eq!(s.percent(SEAT), 100);
        let before = s.count(SEAT);
        s.run(17 * SECOND);
        assert!((15..=19).contains(&(s.count(SEAT) - before)));
        s.net.drop = Box::new(|_, _| false);
        s.run(2 * SECOND);
        assert_eq!(s.loss(SEAT).unwrap().row, 0);
        let mut last = s.percent(SEAT);
        assert!((60..100).contains(&last), "{last}");
        let mut steps = 0;
        for _ in 0..10 {
            s.run(SECOND);
            let now = s.percent(SEAT);
            assert!(now <= last);
            steps += u32::from(now < last);
            last = now;
        }
        assert!(last == 0 && steps >= 6, "{last} {steps}");
    }

    /// Five lost in a row and one later on: the five are told until they are
    /// ten seconds old, although answers came long before.
    #[test]
    fn the_most_lost_in_a_row() {
        let mut s = Sim::new();
        s.want(&[(SEAT, 200)]);
        s.run(20 * SECOND);
        assert_eq!(s.loss(SEAT).unwrap().most, 0);
        let n = s.count(SEAT);
        s.net.drop = Box::new(move |_, i| (n + 1..=n + 5).contains(&i) || i == n + 10);
        s.run(3500 * MS);
        let l = s.loss(SEAT).unwrap();
        assert_eq!((l.row, l.most), (0, 5));
        s.run(6 * SECOND);
        assert_eq!(s.loss(SEAT).unwrap().most, 5);
        s.run(1500 * MS);
        assert_eq!(s.loss(SEAT).unwrap().most, 1);
        s.run(2 * SECOND);
        assert_eq!(s.loss(SEAT).unwrap().most, 0);
        // An outage longer than the window, and than the pings that are kept.
        s.net.drop = Box::new(|_, _| true);
        let n = s.count(SEAT);
        s.run(200 * SECOND);
        s.net.drop = Box::new(|_, _| false);
        let n = s.count(SEAT) - n;
        s.run(4 * SECOND);
        let l = s.loss(SEAT).unwrap();
        assert!(
            l.row == 0 && l.most.abs_diff(n) <= 1 && n > 190,
            "{l:?} {n}"
        );
        s.run(10 * SECOND);
        assert_eq!(s.loss(SEAT).unwrap().most, 0);
    }

    #[test]
    fn totals_and_the_list() {
        let mut s = Sim::new();
        s.want(&[(SWITCH, 500)]);
        s.net.drop = Box::new(|_, n| n.is_multiple_of(4));
        s.run(60 * SECOND);
        let l = s.loss(SWITCH).unwrap();
        let share = l.lost as f64 / l.covered as f64;
        assert!((57 * SECOND..=61 * SECOND).contains(&l.covered));
        assert!((0.22..=0.27).contains(&share), "{share}");
        // Another rate: the totals go on, and so does the pinging.
        s.want(&[(SWITCH, 200)]);
        let before = s.count(SWITCH);
        s.run(10 * SECOND);
        assert!((48..=51).contains(&(s.count(SWITCH) - before)));
        assert!(s.loss(SWITCH).unwrap().covered > l.covered);
        // Taken off the list and put back: from the start, at one rate.
        s.want(&[]);
        assert_eq!(s.p.listed(), 0);
        s.want(&[(SWITCH, 200)]);
        let before = s.count(SWITCH);
        s.run(10 * SECOND);
        assert!((46..=51).contains(&(s.count(SWITCH) - before)));
    }

    /// Somnus stopped: half a minute later nothing is pinged unasked.
    #[test]
    fn the_list_runs_out() {
        let mut s = Sim::new();
        s.want(&[(SEAT, 200)]);
        for _ in 0..29_000 {
            s.step();
        }
        assert_eq!(s.p.listed(), 1);
        for _ in 0..2_000 {
            s.step();
        }
        assert_eq!(s.p.listed(), 0);
        let before = s.count(SEAT);
        for _ in 0..5_000 {
            s.step();
        }
        assert_eq!(s.count(SEAT), before);
    }

    #[test]
    fn answers_that_do_not_count() {
        let mut s = Sim::new();
        s.net.delay = 1200 * MS;
        s.want(&[(SEAT, 200)]);
        s.run(15 * SECOND);
        assert_eq!(s.percent(SEAT), 100);
        let ours = s.p.packet(s.p.ids[0], 1, SEAT);
        let now = s.net.now;
        for b in [
            vec![],
            vec![0x45; 9],
            vec![0xff; 40],
            reply(&[0; SIZE], SEAT),
            reply(&ours, SWITCH), // somebody else answers for the seat
            reply(&ours[..19], SEAT),
        ] {
            assert!(s.p.receive(&b, 0, now).is_none());
        }
        assert_eq!(s.p.answered, 0);
    }

    #[test]
    fn asked_once() {
        let mut s = Sim::new();
        s.p.ask(SEAT, SECOND, "a", s.net.now);
        s.run(60 * MS);
        assert_eq!(s.done, [("a", Ok(3 * MS))]);
        s.net.drop = Box::new(|_, _| true);
        s.p.ask(SWITCH, 400 * MS, "b", s.net.now);
        s.run(390 * MS);
        assert_eq!(s.done.len(), 1);
        s.run(70 * MS);
        assert_eq!(s.done[1], ("b", Err(Miss::Silent)));
        assert_eq!((s.count(SEAT), s.count(SWITCH)), (1, 1));
        // An answer after its time is up changes nothing.
        s.net.drop = Box::new(|_, _| false);
        s.net.delay = 500 * MS;
        s.p.ask(SEAT, 400 * MS, "c", s.net.now);
        s.run(2 * SECOND);
        assert_eq!(s.done[2..], [("c", Err(Miss::Silent))]);
        s.net.fate = Fate::Refused;
        s.p.ask(SEAT, SECOND, "d", s.net.now);
        s.run(60 * MS);
        assert_eq!(s.done[3..], [("d", Err(Miss::Silent))]);
        s.net.fate = Fate::Kept;
        s.p.ask(SEAT, SECOND, "e", s.net.now);
        s.run(60 * MS);
        assert_eq!(s.done[4..], [("e", Err(Miss::Unsent))]);
    }

    /// The server's send buffer is full for a while: nothing is known, so
    /// nothing is lost.
    #[test]
    fn not_sent_is_not_lost() {
        let mut s = Sim::new();
        s.want(&[(SEAT, 200)]);
        s.run(12 * SECOND);
        let was = s.loss(SEAT).unwrap();
        s.net.fate = Fate::Kept;
        s.p.ask(SEAT, SECOND, "a", s.net.now);
        s.run(5 * SECOND);
        assert_eq!(s.done, [("a", Err(Miss::Unsent))]);
        assert_eq!(s.percent(SEAT), 0);
        s.run(6 * SECOND);
        let l = s.loss(SEAT).unwrap();
        assert_eq!((l.lost, l.recent), (0, None));
        assert!(l.covered - was.covered <= 200 * MS);
        s.net.fate = Fate::Gone;
        s.run(3 * SECOND);
        assert_eq!(s.percent(SEAT), 0);
    }

    /// Asked every two seconds (every second: a line), a listed address gets
    /// no more pings than unasked, each question the round trip of a ping of
    /// its own, and a lost one weighs the same whichever it was.
    #[test]
    fn asked_of_a_listed_address() {
        for (every, ask) in [(200, 2), (500, 2), (500, 1), (100, 1)] {
            let mut s = Sim::new();
            s.want(&[(SEAT, every)]);
            s.run(SECOND);
            let before = s.count(SEAT);
            for i in 0..300 {
                // Each round trip is another one, so none can be told twice.
                s.net.delay = (1 + i % 400) * MS / 10;
                s.p.ask(SEAT, SECOND, "a", s.net.now);
                s.run(ask * SECOND);
                assert_eq!(s.done.len() as i64, i + 1);
                assert_eq!(s.done.last(), Some(&("a", Ok(s.net.delay))));
            }
            let (n, even) = (s.count(SEAT) - before, (300 * ask * 1000 / every) as u32);
            assert!((even - 2..=even + 2).contains(&n), "{n} for {even}");
            // The one that answers a question is lost, and nothing else.
            let was = s.loss(SEAT).unwrap();
            let next = s.count(SEAT);
            s.p.ask(SEAT, 400 * MS, "lost", s.net.now);
            while !s.p.later.is_empty() {
                let n = s.count(SEAT) + 1;
                s.net.drop = Box::new(move |_, i| i == n);
                s.step();
            }
            assert!(s.count(SEAT) > next);
            s.net.drop = Box::new(|_, _| false);
            s.run(1500 * MS);
            assert_eq!(s.done.last(), Some(&("lost", Err(Miss::Silent))));
            let l = s.loss(SEAT).unwrap();
            assert_eq!(l.lost - was.lost, every * MS);
            assert_eq!(s.percent(SEAT), every / 100);
        }
    }

    /// Questions faster than the list: each has its ping, and the listed ones
    /// between them are left out.
    #[test]
    fn asked_more_often_than_listed() {
        let mut s = Sim::new();
        s.want(&[(SWITCH, 10_000)]);
        for _ in 0..60 {
            s.p.ask(SWITCH, SECOND, "a", s.net.now);
            s.run(2 * SECOND);
        }
        assert_eq!(s.done.len(), 60);
        assert!((60..=74).contains(&s.count(SWITCH)), "{}", s.count(SWITCH));
        // Absent: once a second with the questions, not beside them.
        s.want(&[(SWITCH, 500)]);
        s.net.drop = Box::new(|_, _| true);
        s.run(20 * SECOND);
        let before = s.count(SWITCH);
        for _ in 0..30 {
            s.p.ask(SWITCH, 400 * MS, "b", s.net.now);
            s.run(SECOND);
        }
        assert!((29..=32).contains(&(s.count(SWITCH) - before)));
        assert_eq!(s.percent(SWITCH), 100);
        // Taken off the list while a question is open: it is answered.
        s.net.drop = Box::new(|_, _| false);
        s.done.clear();
        s.p.ask(SWITCH, SECOND, "c", s.net.now);
        while !s.p.later.is_empty() {
            s.step();
        }
        s.want(&[]);
        s.run(60 * MS);
        assert_eq!(s.done, [("c", Ok(3 * MS))]);
    }

    /// The server was busy for 50 ms: the network was not slower for it. When
    /// the wall clock is set in between, our own clock has to do.
    #[test]
    fn time_of_the_kernel() {
        let mut s = Sim::new();
        s.late = 50 * MS;
        let mut ask = |set: i64| {
            let before = s.net.sent.values().sum::<u32>();
            s.p.ask(SEAT, SECOND, "a", s.net.now);
            while s.net.sent.values().sum::<u32>() == before {
                s.step();
            }
            s.net.ahead += set;
            s.run(100 * MS);
            s.done.pop().unwrap().1.unwrap() / MS
        };
        assert_eq!(ask(0), 3);
        assert_eq!(ask(-3600 * SECOND), 53);
        assert_eq!(ask(3600 * SECOND), 53);
    }

    /// A switch that answers on a 10 ms beat, with a clock 25 millionths off
    /// ours: at an even pace of 2 s its round trip climbs by 10 ms in 200
    /// questions. With the random moments it does not.
    #[test]
    fn no_false_climb() {
        let slope = |spread: bool| {
            let mut s = Sim::new();
            let mut v: Vec<f64> = vec![];
            for i in 0..200 {
                let turn = i * 2 * SECOND + 1;
                let at = if spread {
                    s.p.ask(SEAT, SECOND, "a", turn);
                    s.p.later.pop().unwrap().at
                } else {
                    turn
                };
                let beat = 10 * MS + 10 * MS * 25 / 1_000_000;
                v.push((beat - at % beat) as f64 / MS as f64);
            }
            let mean = |v: &[f64]| v.iter().sum::<f64>() / v.len() as f64;
            (mean(&v[..50]) - mean(&v[150..])).abs()
        };
        assert!(slope(false) > 7.0, "{}", slope(false));
        assert!(slope(true) < 2.0, "{}", slope(true));
    }

    /// The random moments leave the pace alone, and are spread evenly.
    #[test]
    fn spread_and_pace() {
        let mut s = Sim::new();
        s.want(&[(SEAT, 200)]);
        s.run(600 * SECOND);
        assert!((2995..=3001).contains(&s.count(SEAT)), "{}", s.count(SEAT));
        let mut parts = [0; 5];
        for _ in 0..5000 {
            parts[(s.p.dice.below(SPREAD) * 5 / SPREAD) as usize] += 1;
        }
        assert!(parts.iter().all(|n| (900..1100).contains(n)), "{parts:?}");
    }
}
