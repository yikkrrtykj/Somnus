//! The small part of HTTP/1.1 that Prometheus and Somnus speak to us, on
//! loopback: requests with an optional sized body, answered in order.

const MAX_HEAD: usize = 8 << 10;
/// Room for the list of some ten thousand addresses.
const MAX_BODY: usize = 256 << 10;

#[derive(Debug, PartialEq)]
pub struct Request {
    pub method: String,
    pub path: String,
    pub query: Vec<(String, String)>,
    /// How long Prometheus waits for this scrape, in seconds.
    pub patience: Option<f64>,
    pub body: Vec<u8>,
    pub close: bool,
}

impl Request {
    pub fn param(&self, name: &str) -> &str {
        self.query
            .iter()
            .find(|(k, _)| k == name)
            .map_or("", |(_, v)| v)
    }
}

#[derive(Debug, PartialEq)]
pub enum Parsed {
    /// Not all of it is here yet.
    More,
    /// Answer with this status and hang up.
    Bad(u16),
    /// A request, and how many bytes it took.
    Whole(Request, usize),
}

pub fn unescape(s: &str) -> Option<String> {
    let mut out = Vec::with_capacity(s.len());
    let mut b = s.bytes();
    while let Some(c) = b.next() {
        out.push(match c {
            b'+' => b' ',
            b'%' => {
                let hex = |c: u8| char::from(c).to_digit(16);
                (hex(b.next()?)? * 16 + hex(b.next()?)?) as u8
            }
            c => c,
        });
    }
    String::from_utf8(out).ok()
}

pub fn parse(buf: &[u8]) -> Parsed {
    let mut headers = [httparse::EMPTY_HEADER; 32];
    let mut r = httparse::Request::new(&mut headers);
    let head = match r.parse(buf) {
        Ok(httparse::Status::Complete(n)) if n <= MAX_HEAD => n,
        Ok(httparse::Status::Partial) if buf.len() < MAX_HEAD => return Parsed::More,
        Ok(_) | Err(httparse::Error::TooManyHeaders) => return Parsed::Bad(431),
        Err(_) => return Parsed::Bad(400),
    };
    let (mut patience, mut length, mut close) = (None, 0, r.version == Some(0));
    for h in r.headers.iter() {
        let value = str::from_utf8(h.value).unwrap_or("").trim();
        if h.name
            .eq_ignore_ascii_case("X-Prometheus-Scrape-Timeout-Seconds")
        {
            match value.parse::<f64>() {
                Ok(s) if s.is_finite() => patience = Some(s),
                _ => return Parsed::Bad(400),
            }
        } else if h.name.eq_ignore_ascii_case("Content-Length") {
            match value.parse::<usize>() {
                Ok(n) if n <= MAX_BODY => length = n,
                Ok(_) => return Parsed::Bad(413),
                Err(_) => return Parsed::Bad(400),
            }
        } else if h.name.eq_ignore_ascii_case("Transfer-Encoding") {
            return Parsed::Bad(411);
        } else if h.name.eq_ignore_ascii_case("Connection") {
            close |= value.eq_ignore_ascii_case("close");
        }
    }
    let Some(body) = buf.get(head..head + length) else {
        return Parsed::More;
    };
    let target = r.path.unwrap_or("");
    let (path, query) = target.split_once('?').unwrap_or((target, ""));
    let query = query
        .split('&')
        .filter(|p| !p.is_empty())
        .map(|p| {
            let (k, v) = p.split_once('=').unwrap_or((p, ""));
            Some((unescape(k)?, unescape(v)?))
        })
        .collect::<Option<Vec<_>>>();
    let Some(query) = query else {
        return Parsed::Bad(400);
    };
    let request = Request {
        method: r.method.unwrap_or("").to_owned(),
        path: path.to_owned(),
        query,
        patience,
        body: body.to_owned(),
        close,
    };
    Parsed::Whole(request, head + length)
}

pub fn respond(out: &mut Vec<u8>, status: u16, body: &str, close: bool) {
    let reason = match status {
        200 => "OK",
        400 => "Bad Request",
        404 => "Not Found",
        405 => "Method Not Allowed",
        409 => "Conflict",
        411 => "Length Required",
        413 => "Content Too Large",
        500 => "Internal Server Error",
        503 => "Service Unavailable",
        431 => "Request Header Fields Too Large",
        _ => "Error",
    };
    let close = if close { "Connection: close\r\n" } else { "" };
    out.extend_from_slice(
        format!(
            "HTTP/1.1 {status} {reason}\r\nContent-Type: text/plain; version=0.0.4; charset=utf-8\r\nContent-Length: {}\r\n{close}\r\n{body}",
            body.len()
        )
        .as_bytes(),
    );
}

#[cfg(test)]
mod tests {
    use super::*;

    fn whole(s: &str) -> (Request, usize) {
        match parse(s.as_bytes()) {
            Parsed::Whole(r, n) => (r, n),
            p => panic!("{p:?} for {s:?}"),
        }
    }

    #[test]
    fn a_scrape() {
        let s = "GET /probe?hostname=live.example&module=http_answer&target=https%3A%2F%2F10.0.0.6%3A8443%2Fok HTTP/1.1\r\nHost: x\r\nX-Prometheus-Scrape-Timeout-Seconds: 1.8\r\n\r\n";
        let (r, n) = whole(&format!("{s}GET /next"));
        assert_eq!(n, s.len());
        assert_eq!((r.method.as_str(), r.path.as_str()), ("GET", "/probe"));
        assert_eq!(r.param("target"), "https://10.0.0.6:8443/ok");
        assert_eq!(r.param("hostname"), "live.example");
        assert_eq!(r.param("absent"), "");
        assert_eq!((r.patience, r.close), (Some(1.8), false));
        for cut in 0..s.len() {
            assert_eq!(parse(&s.as_bytes()[..cut]), Parsed::More, "{cut}");
        }
    }

    #[test]
    fn a_list() {
        let s = "POST /v1/pings HTTP/1.1\r\nHost: x\r\nContent-Length: 13\r\nConnection: close\r\n\r\n10.0.0.1 500\n";
        let (r, _) = whole(s);
        assert_eq!((r.body.as_slice(), r.close), (&b"10.0.0.1 500\n"[..], true));
        assert_eq!(parse(&s.as_bytes()[..s.len() - 1]), Parsed::More);
    }

    #[test]
    fn refused() {
        let many = "a: b\r\n".repeat(40);
        let long = format!("GET /{}", "a".repeat(MAX_HEAD));
        for (s, want) in [
            ("nonsense\r\n\r\n", 400),
            ("GET /probe?target=%zz HTTP/1.1\r\n\r\n", 400),
            ("GET /probe?target=%ff HTTP/1.1\r\n\r\n", 400),
            ("POST / HTTP/1.1\r\nContent-Length: -1\r\n\r\n", 400),
            ("POST / HTTP/1.1\r\nContent-Length: 999999\r\n\r\n", 413),
            ("POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n", 411),
            (
                "GET / HTTP/1.1\r\nX-Prometheus-Scrape-Timeout-Seconds: NaN\r\n\r\n",
                400,
            ),
            (&format!("GET / HTTP/1.1\r\n{many}\r\n"), 431),
            (&long, 431),
        ] {
            assert_eq!(parse(s.as_bytes()), Parsed::Bad(want), "{s:.60}");
        }
    }
}
