//! The operating system: clocks, the ICMP sockets and epoll. The only file
//! with unsafe code.

use std::io;
use std::mem::{size_of, zeroed};
use std::os::fd::{AsRawFd, FromRawFd, OwnedFd, RawFd};

use crate::ping::{Fate, Sent, Wire};

fn clock(id: libc::clockid_t) -> i64 {
    let mut t = libc::timespec {
        tv_sec: 0,
        tv_nsec: 0,
    };
    // SAFETY: t outlives the call.
    unsafe { libc::clock_gettime(id, &raw mut t) };
    nanos(t)
}

fn nanos(t: libc::timespec) -> i64 {
    #[allow(clippy::useless_conversion)] // i32 on some targets
    let (s, n) = (i64::from(t.tv_sec), i64::from(t.tv_nsec));
    s * 1_000_000_000 + n
}

/// Nanoseconds that never go back.
pub fn mono() -> i64 {
    clock(libc::CLOCK_MONOTONIC)
}

/// The wall clock, which the kernel stamps packets with.
fn real() -> i64 {
    clock(libc::CLOCK_REALTIME)
}

fn check(n: libc::c_int) -> io::Result<libc::c_int> {
    if n < 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(n)
}

fn owned(fd: RawFd) -> OwnedFd {
    // SAFETY: fd was just made and belongs to nobody else.
    unsafe { OwnedFd::from_raw_fd(fd) }
}

/// From linux/icmp.h, which libc leaves out.
const ICMP_FILTER: libc::c_int = 1;

/// How many sockets the packets go out by. One to a host of our own network
/// that is not there stays in the send buffer for the seconds the system looks
/// for it. In a single buffer many of these leave no room for the packets to
/// the hosts that are there.
const WAYS: usize = 16;

/// The ICMP sockets. They need `CAP_NET_RAW` and nothing else.
pub struct Icmp {
    fd: OwnedFd,
    out: Vec<OwnedFd>,
    buf: [u8; 1500],
}

fn icmp() -> io::Result<OwnedFd> {
    // SAFETY: a plain system call.
    let fd = unsafe {
        libc::socket(
            libc::AF_INET,
            libc::SOCK_RAW | libc::SOCK_NONBLOCK | libc::SOCK_CLOEXEC,
            libc::IPPROTO_ICMP,
        )
    };
    Ok(owned(check(fd)?))
}

fn set(fd: &OwnedFd, level: libc::c_int, option: libc::c_int, value: u32) -> io::Result<()> {
    // SAFETY: the value outlives the call.
    check(unsafe {
        libc::setsockopt(
            fd.as_raw_fd(),
            level,
            option,
            (&raw const value).cast(),
            size_of::<u32>() as libc::socklen_t,
        )
    })?;
    Ok(())
}

impl Icmp {
    pub fn open() -> io::Result<Self> {
        let fd = icmp()?;
        // Echo replies only: every other bit is filtered in the kernel.
        set(&fd, libc::SOL_RAW, ICMP_FILTER, !1)?;
        // The time of arrival by the kernel, so a busy server does not make
        // the network look slow.
        set(&fd, libc::SOL_SOCKET, libc::SO_TIMESTAMPNS, 1)?;
        set(&fd, libc::SOL_SOCKET, libc::SO_RCVBUF, 1 << 20)?;
        let mut out = Vec::with_capacity(WAYS);
        for _ in 0..WAYS {
            let fd = icmp()?;
            set(&fd, libc::SOL_RAW, ICMP_FILTER, !0)?; // these read nothing
            set(&fd, libc::SOL_SOCKET, libc::SO_SNDBUF, 1 << 20)?;
            out.push(fd);
        }
        Ok(Self {
            fd,
            out,
            buf: [0; 1500],
        })
    }

    /// The next packet with its IP header, and when the kernel got it.
    pub fn recv(&mut self) -> Option<(&[u8], i64)> {
        recv(&self.fd, &mut self.buf)
    }
}

fn recv<'a>(fd: &OwnedFd, buf: &'a mut [u8]) -> Option<(&'a [u8], i64)> {
    let mut control = [0u64; 16]; // aligned for cmsghdr
    // SAFETY: every pointer of m is to something that outlives the call, and
    // the control messages are walked with the macros made for it.
    let (n, at) = unsafe {
        let mut iov = libc::iovec {
            iov_base: buf.as_mut_ptr().cast(),
            iov_len: buf.len(),
        };
        let mut m: libc::msghdr = zeroed();
        m.msg_iov = &raw mut iov;
        m.msg_iovlen = 1;
        m.msg_control = control.as_mut_ptr().cast();
        m.msg_controllen = size_of_val(&control) as _;
        let n = libc::recvmsg(fd.as_raw_fd(), &raw mut m, 0);
        if n < 0 {
            return None;
        }
        let mut at = 0;
        let mut c = libc::CMSG_FIRSTHDR(&raw const m);
        while !c.is_null() {
            if (*c).cmsg_level == libc::SOL_SOCKET && (*c).cmsg_type == libc::SCM_TIMESTAMPNS {
                at = nanos(libc::CMSG_DATA(c).cast::<libc::timespec>().read_unaligned());
            }
            c = libc::CMSG_NXTHDR(&raw const m, c);
        }
        (n as usize, at)
    };
    Some((&buf[..n], at))
}

impl AsRawFd for Icmp {
    fn as_raw_fd(&self) -> RawFd {
        self.fd.as_raw_fd()
    }
}

impl Wire for Icmp {
    fn send(&mut self, packet: &[u8], to: u32) -> (Sent, Fate) {
        send(&self.out[to as usize % WAYS], packet, to)
    }
}

fn send(fd: &OwnedFd, packet: &[u8], to: u32) -> (Sent, Fate) {
    // SAFETY: the address and the packet outlive the call.
    let (sent, n) = unsafe {
        let mut a: libc::sockaddr_in = zeroed();
        a.sin_family = libc::AF_INET as libc::sa_family_t;
        a.sin_addr.s_addr = to.to_be();
        // The clocks are read last, right before the packet goes.
        let mono = mono();
        let real = real();
        let n = libc::sendto(
            fd.as_raw_fd(),
            packet.as_ptr().cast(),
            packet.len(),
            0,
            (&raw const a).cast(),
            size_of::<libc::sockaddr_in>() as libc::socklen_t,
        );
        (Sent { real, mono }, n)
    };
    if n >= 0 {
        return (sent, Fate::Gone);
    }
    let full = matches!(
        io::Error::last_os_error().raw_os_error(),
        Some(libc::EAGAIN | libc::ENOBUFS | libc::ENOMEM)
    );
    (sent, if full { Fate::Kept } else { Fate::Refused })
}

/// The socket of one trace: it sends packets that may only go so far, and gets
/// the answers of the routers they end at.
pub struct TraceSocket {
    fd: OwnedFd,
    buf: [u8; 1500],
}

impl TraceSocket {
    pub fn open() -> io::Result<Self> {
        let fd = icmp()?;
        // Echo replies, "unreachable" and "time exceeded".
        set(&fd, libc::SOL_RAW, ICMP_FILTER, !(1 | 1 << 3 | 1 << 11))?;
        set(&fd, libc::SOL_SOCKET, libc::SO_TIMESTAMPNS, 1)?;
        // The answers to all other pings come here as well.
        set(&fd, libc::SOL_SOCKET, libc::SO_RCVBUF, 1 << 20)?;
        Ok(Self { fd, buf: [0; 1500] })
    }

    pub fn send(&mut self, ttl: u8, packet: &[u8], to: u32) -> io::Result<Sent> {
        set(&self.fd, libc::IPPROTO_IP, libc::IP_TTL, u32::from(ttl))?;
        Ok(send(&self.fd, packet, to).0)
    }

    pub fn recv(&mut self) -> Option<(&[u8], i64)> {
        recv(&self.fd, &mut self.buf)
    }

    /// Waits for a packet or until the clock says at.
    pub fn wait(&self, at: i64) -> io::Result<()> {
        let mut p = libc::pollfd {
            fd: self.fd.as_raw_fd(),
            events: libc::POLLIN,
            revents: 0,
        };
        // Up to the next millisecond, or it would spin for the last one.
        let ms = (at - mono()).max(0) / 1_000_000 + 1;
        // SAFETY: p outlives the call.
        match check(unsafe { libc::poll(&raw mut p, 1, ms as libc::c_int) }) {
            Err(e) if e.kind() != io::ErrorKind::Interrupted => Err(e),
            _ => Ok(()),
        }
    }
}

/// Wakes up when a socket is ready or a time has come.
pub struct Poller {
    ep: OwnedFd,
    timer: OwnedFd,
    set_to: i64,
}

pub const TIMER: u64 = u64::MAX;

impl Poller {
    pub fn new() -> io::Result<Self> {
        // SAFETY: plain system calls.
        let (ep, timer) = unsafe {
            (
                owned(check(libc::epoll_create1(libc::EPOLL_CLOEXEC))?),
                owned(check(libc::timerfd_create(
                    libc::CLOCK_MONOTONIC,
                    libc::TFD_NONBLOCK | libc::TFD_CLOEXEC,
                ))?),
            )
        };
        let p = Self {
            ep,
            timer,
            set_to: 0,
        };
        p.watch(p.timer.as_raw_fd(), TIMER, false)?;
        Ok(p)
    }

    /// Watches fd for something to read, and to write if asked. It is
    /// forgotten when fd is closed.
    pub fn watch(&self, fd: RawFd, key: u64, write: bool) -> io::Result<()> {
        let mut e = libc::epoll_event {
            events: (libc::EPOLLIN | if write { libc::EPOLLOUT } else { 0 }) as u32,
            u64: key,
        };
        // SAFETY: e outlives the calls.
        unsafe {
            let ep = self.ep.as_raw_fd();
            if libc::epoll_ctl(ep, libc::EPOLL_CTL_MOD, fd, &raw mut e) < 0 {
                check(libc::epoll_ctl(ep, libc::EPOLL_CTL_ADD, fd, &raw mut e))?;
            }
        }
        Ok(())
    }

    /// Waits for a watched fd or until the clock says at, and lists the keys.
    pub fn wait(&mut self, at: i64, ready: &mut Vec<u64>) -> io::Result<()> {
        ready.clear();
        if at != self.set_to {
            self.set_to = at;
            let at = at.max(1); // 0 would stop the timer
            // SAFETY: t outlives the call.
            unsafe {
                let mut t: libc::itimerspec = zeroed();
                t.it_value.tv_sec = (at / 1_000_000_000) as _;
                t.it_value.tv_nsec = (at % 1_000_000_000) as _;
                check(libc::timerfd_settime(
                    self.timer.as_raw_fd(),
                    libc::TFD_TIMER_ABSTIME,
                    &raw const t,
                    std::ptr::null_mut(),
                ))?;
            }
        }
        let mut events = [libc::epoll_event { events: 0, u64: 0 }; 64];
        // SAFETY: the kernel writes at most the 64 events there is room for.
        let n = unsafe {
            libc::epoll_wait(
                self.ep.as_raw_fd(),
                events.as_mut_ptr(),
                events.len() as libc::c_int,
                -1,
            )
        };
        match check(n) {
            Ok(n) => {
                for e in &events[..n as usize] {
                    let key = e.u64;
                    if key == TIMER {
                        self.set_to = 0;
                        let mut b = 0u64;
                        // SAFETY: a timerfd gives eight bytes.
                        unsafe {
                            libc::read(self.timer.as_raw_fd(), (&raw mut b).cast(), 8);
                        }
                    } else {
                        ready.push(key);
                    }
                }
                Ok(())
            }
            Err(e) if e.kind() == io::ErrorKind::Interrupted => Ok(()),
            Err(e) => Err(e),
        }
    }
}

/// Random bytes for the marks of our own packets.
pub fn random<const N: usize>() -> io::Result<[u8; N]> {
    let mut b = [0; N];
    io::Read::read_exact(&mut std::fs::File::open("/dev/urandom")?, &mut b)?;
    Ok(b)
}
