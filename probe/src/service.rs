//! Checks of a service: a TCP port, a web page. Each runs on a thread of its
//! own with ordinary blocking calls and one deadline over all of them.

use std::io::{self, Read, Write};
use std::net::{SocketAddrV4, TcpStream};
use std::sync::{Arc, OnceLock};
use std::time::{Duration, Instant};

use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
use rustls::{ClientConfig, ClientConnection, DigitallySignedStruct, SignatureScheme, StreamOwned};

use crate::api::Web;

/// Answers of a web service that is up. A login page and a redirect count
/// (and the redirect is not followed), an error of the server does not.
const GOOD: [u16; 15] = [
    200, 201, 202, 203, 204, 206, 300, 301, 302, 303, 304, 307, 308, 401, 403,
];
const REDIRECT: [u16; 5] = [301, 302, 303, 307, 308];
const MAX_HEAD: usize = 64 << 10;

/// A connection whose every call ends when the time is up.
struct Timed {
    s: TcpStream,
    until: Instant,
}

fn left(until: Instant) -> io::Result<Duration> {
    let d = until.saturating_duration_since(Instant::now());
    if d.is_zero() {
        return Err(io::ErrorKind::TimedOut.into());
    }
    Ok(d)
}

impl Timed {
    fn connect(at: SocketAddrV4, until: Instant) -> io::Result<Self> {
        let s = TcpStream::connect_timeout(&at.into(), left(until)?)?;
        s.set_nodelay(true)?;
        Ok(Self { s, until })
    }
}

impl Read for Timed {
    fn read(&mut self, b: &mut [u8]) -> io::Result<usize> {
        self.s.set_read_timeout(Some(left(self.until)?))?;
        self.s.read(b)
    }
}

impl Write for Timed {
    fn write(&mut self, b: &[u8]) -> io::Result<usize> {
        self.s.set_write_timeout(Some(left(self.until)?))?;
        self.s.write(b)
    }
    fn flush(&mut self) -> io::Result<()> {
        self.s.flush()
    }
}

/// Whether the port accepts a connection.
pub fn tcp(at: SocketAddrV4, timeout: Duration) -> bool {
    Timed::connect(at, Instant::now() + timeout).is_ok()
}

/// Asks for the page and reads it to its end. Returns whether the service is
/// up, and the status code (0: it did not come to one).
pub fn web(w: &Web, timeout: Duration) -> (bool, u16) {
    let until = Instant::now() + timeout;
    let run = || -> io::Result<(bool, u16)> {
        let s = Timed::connect(w.at, until)?;
        if !w.tls {
            return Ok(get(s, w));
        }
        // By name when there is one: a server picks its site by it.
        let name = ServerName::try_from(w.host.clone())
            .unwrap_or_else(|_| ServerName::IpAddress((*w.at.ip()).into()));
        let c = ClientConnection::new(tls(), name).map_err(io::Error::other)?;
        Ok(get(StreamOwned::new(c, s), w))
    };
    run().unwrap_or((false, 0))
}

fn get(mut s: impl Read + Write, w: &Web) -> (bool, u16) {
    let mut code = 0;
    let ok = exchange(&mut s, w, &mut code).unwrap_or(false);
    (ok, code)
}

/// What the head of an answer says.
struct Head {
    status: u16,
    /// Where the page begins, how long it is, and how it comes.
    len: usize,
    length: Option<u64>,
    chunked: bool,
    moved: bool,
}

fn bad(what: &str) -> io::Error {
    io::Error::new(io::ErrorKind::InvalidData, what)
}

/// Reads some more. The end comes too early here.
fn more(s: &mut impl Read, buf: &mut Vec<u8>) -> io::Result<()> {
    let mut b = [0; 4096];
    loop {
        match s.read(&mut b) {
            Ok(0) => return Err(bad("broke off")),
            Ok(n) => {
                buf.extend_from_slice(&b[..n]);
                return Ok(());
            }
            Err(e) if e.kind() == io::ErrorKind::Interrupted => {}
            Err(e) => return Err(e),
        }
    }
}

fn exchange(s: &mut (impl Read + Write), w: &Web, code: &mut u16) -> io::Result<bool> {
    s.write_all(
        format!(
            "GET {} HTTP/1.1\r\nHost: {}\r\nUser-Agent: somnus-probe\r\nAccept-Encoding: identity\r\nConnection: close\r\n\r\n",
            w.path, w.host
        )
        .as_bytes(),
    )?;
    s.flush()?;
    let mut buf = Vec::with_capacity(4096);
    let head = loop {
        match read_head(&buf)? {
            // "100 Continue" and the like come before the answer.
            Some(h) if (100..200).contains(&h.status) && h.status != 101 => {
                buf.drain(..h.len);
            }
            Some(h) => break h,
            None => more(s, &mut buf)?,
        }
    };
    *code = head.status;
    if !GOOD.contains(code) {
        return Ok(false);
    }
    // Like a browser that goes elsewhere: the page itself is not wanted.
    if head.moved || matches!(*code, 204 | 304) {
        return Ok(true);
    }
    // A page that breaks off, or never ends, is a service that does not work.
    buf.drain(..head.len);
    if head.chunked {
        read_chunks(s, buf)?;
    } else if let Some(length) = head.length {
        skip(s, &mut buf, length)?;
    } else {
        match io::copy(s, &mut io::sink()) {
            // Many servers hang up without the closing word of TLS.
            Err(e) if e.kind() != io::ErrorKind::UnexpectedEof => return Err(e),
            _ => {}
        }
    }
    Ok(true)
}

fn read_head(buf: &[u8]) -> io::Result<Option<Head>> {
    let mut headers = [httparse::EMPTY_HEADER; 128];
    let mut r = httparse::Response::new(&mut headers);
    let len = match r.parse(buf) {
        Ok(httparse::Status::Complete(n)) => n,
        Ok(httparse::Status::Partial) if buf.len() < MAX_HEAD => return Ok(None),
        _ => return Err(bad("not HTTP")),
    };
    let get = |name: &str| {
        let h = r.headers.iter().find(|h| h.name.eq_ignore_ascii_case(name));
        h.map(|h| String::from_utf8_lossy(h.value).trim().to_owned())
    };
    let status = r.code.unwrap_or(0);
    let chunked =
        get("Transfer-Encoding").is_some_and(|v| v.to_ascii_lowercase().ends_with("chunked"));
    let length = match get("Content-Length") {
        Some(v) if !chunked => Some(v.parse().map_err(|_| bad("Content-Length"))?),
        _ => None,
    };
    Ok(Some(Head {
        status,
        len,
        length,
        chunked,
        moved: REDIRECT.contains(&status) && get("Location").is_some(),
    }))
}

/// Reads n bytes past what is in buf, and leaves there what follows them.
fn skip(s: &mut impl Read, buf: &mut Vec<u8>, mut n: u64) -> io::Result<()> {
    while n > buf.len() as u64 {
        n -= buf.len() as u64;
        buf.clear();
        more(s, buf)?;
    }
    buf.drain(..n as usize);
    Ok(())
}

fn read_chunks(s: &mut impl Read, mut buf: Vec<u8>) -> io::Result<()> {
    loop {
        match httparse::parse_chunk_size(&buf) {
            Ok(httparse::Status::Complete((_, 0))) => return Ok(()),
            Ok(httparse::Status::Complete((n, size))) => {
                buf.drain(..n);
                // The line end after it is part of the chunk.
                let size = size.checked_add(2).ok_or_else(|| bad("chunk"))?;
                skip(s, &mut buf, size)?;
            }
            Ok(httparse::Status::Partial) if buf.len() < 1024 => more(s, &mut buf)?,
            _ => return Err(bad("chunk")),
        }
    }
}

fn tls() -> Arc<ClientConfig> {
    static CONFIG: OnceLock<Arc<ClientConfig>> = OnceLock::new();
    CONFIG
        .get_or_init(|| {
            // Deprecated for want of post-quantum algorithms: there is no
            // secret here to keep that long.
            #[allow(deprecated)]
            let mut provider = rustls::crypto::ring::default_provider();
            // Last, so a server that has better takes that.
            let old = crate::cbc::suites(&provider.cipher_suites);
            provider.cipher_suites.extend(old);
            let provider = Arc::new(provider);
            let schemes = provider
                .signature_verification_algorithms
                .supported_schemes();
            let mut c = ClientConfig::builder_with_provider(provider)
                .with_safe_default_protocol_versions()
                .expect("the versions rustls knows")
                .dangerous()
                .with_custom_certificate_verifier(Arc::new(AnyCertificate(schemes)))
                .with_no_client_auth();
            c.alpn_protocols = vec![b"http/1.1".to_vec()];
            Arc::new(c)
        })
        .clone()
}

/// Sites on a venue network have certificates of their own: whether the
/// service answers is asked, not who it is. Nothing secret is ever sent.
#[derive(Debug)]
struct AnyCertificate(Vec<SignatureScheme>);

impl ServerCertVerifier for AnyCertificate {
    fn verify_server_cert(
        &self,
        _: &CertificateDer<'_>,
        _: &[CertificateDer<'_>],
        _: &ServerName<'_>,
        _: &[u8],
        _: UnixTime,
    ) -> Result<ServerCertVerified, rustls::Error> {
        Ok(ServerCertVerified::assertion())
    }
    fn verify_tls12_signature(
        &self,
        _: &[u8],
        _: &CertificateDer<'_>,
        _: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }
    fn verify_tls13_signature(
        &self,
        _: &[u8],
        _: &CertificateDer<'_>,
        _: &DigitallySignedStruct,
    ) -> Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }
    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        self.0.clone()
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::TcpListener;
    use std::thread;

    /// Serves one connection the given pieces, then hangs up (or holds on).
    fn serve(pieces: &'static [&'static str], hold: bool) -> Web {
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let std::net::SocketAddr::V4(at) = l.local_addr().unwrap() else {
            unreachable!()
        };
        thread::spawn(move || {
            let (mut s, _) = l.accept().unwrap();
            let mut b = [0; 2048];
            let n = s.read(&mut b).unwrap();
            assert!(b[..n].starts_with(b"GET /ok HTTP/1.1\r\nHost: live.example\r\n"));
            for p in pieces {
                s.write_all(p.as_bytes()).unwrap();
                thread::sleep(Duration::from_millis(5));
            }
            if hold {
                thread::sleep(Duration::from_secs(2));
            }
        });
        Web {
            at,
            tls: false,
            host: "live.example".into(),
            path: "/ok".into(),
        }
    }

    #[test]
    fn answers_of_web_services() {
        for (what, pieces, hold, want) in [
            (
                "a page",
                &["HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nhe", "llo"][..],
                true,
                (true, 200),
            ),
            (
                "in chunks",
                &[
                    "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhel",
                    "lo\r\n1",
                    "0\r\n0123456789abcdef\r\n0\r\n\r\n",
                ],
                true,
                (true, 200),
            ),
            (
                "until it hangs up",
                &["HTTP/1.0 200 OK\r\n\r\n", "hello"],
                false,
                (true, 200),
            ),
            (
                "after 100",
                &["HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 204 None\r\n\r\n"],
                true,
                (true, 204),
            ),
            (
                "a login page",
                &["HTTP/1.1 401 No\r\nContent-Length: 0\r\n\r\n"],
                true,
                (true, 401),
            ),
            (
                "a redirect, not followed",
                &["HTTP/1.1 302 Found\r\nLocation: http://192.0.2.1/\r\nContent-Length: 9\r\n\r\n"],
                true,
                (true, 302),
            ),
            (
                "an error",
                &["HTTP/1.1 502 Bad\r\nContent-Length: 0\r\n\r\n"],
                true,
                (false, 502),
            ),
            (
                "not found",
                &["HTTP/1.1 404 No\r\nContent-Length: 0\r\n\r\n"],
                true,
                (false, 404),
            ),
            (
                "breaks off",
                &["HTTP/1.1 200 OK\r\nContent-Length: 50\r\n\r\nhello"],
                false,
                (false, 200),
            ),
            (
                "breaks off in chunks",
                &["HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n"],
                false,
                (false, 200),
            ),
            (
                "never ends",
                &["HTTP/1.1 200 OK\r\n\r\nhello"],
                true,
                (false, 200),
            ),
            ("not HTTP", &["SSH-2.0-x\r\n"], false, (false, 0)),
            ("nothing", &[], false, (false, 0)),
        ] {
            let w = serve(pieces, hold);
            assert_eq!(web(&w, Duration::from_millis(400)), want, "{what}");
        }
    }

    #[test]
    fn ports() {
        let l = TcpListener::bind("127.0.0.1:0").unwrap();
        let std::net::SocketAddr::V4(at) = l.local_addr().unwrap() else {
            unreachable!()
        };
        assert!(tcp(at, Duration::from_secs(1)));
        drop(l);
        assert!(!tcp(at, Duration::from_secs(1)));
        assert!(!tcp(at, Duration::ZERO));
    }
}
