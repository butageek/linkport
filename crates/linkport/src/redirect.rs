//! Redirect resolution for tracker/shortener links.
//!
//! When a clicked link is marked as a wrapper — by a rule with the
//! `resolve` target matching it, or (legacy config) by its host sitting in
//! `redirect_hosts` with no rule matched — the hot path calls [`resolve`]
//! to follow the HTTP redirect chain, reading only status + `Location`
//! headers, never response bodies, so the rules can be evaluated against
//! the final destination. Only links the user marked are ever contacted.
//!
//! A chain that yields no redirect, or that cannot be followed (offline,
//! timeout, non-web scheme), returns `None` and the caller routes the
//! clicked link itself.

use std::net::{IpAddr, Ipv4Addr, Ipv6Addr, ToSocketAddrs};
use std::time::Duration;
use url::{Host, Url};

const MAX_HOPS: usize = 5;
const TIMEOUT: Duration = Duration::from_secs(5);

/// Follow redirects starting at `start`. Returns the final URL when at
/// least one redirect happened, `None` on error, no redirect, non-web
/// schemes, or disallowed private/loopback targets (best effort: routing
/// falls back to the original URL).
pub fn resolve(start: &str) -> Option<String> {
    resolve_with_policy(start, false)
}

fn resolve_with_policy(start: &str, allow_private: bool) -> Option<String> {
    let start_url = Url::parse(start).ok()?;
    if !is_allowed_url(&start_url, allow_private) {
        return None;
    }

    // Browser-like headers: click trackers commonly 406 non-browser
    // clients, and this fetch must look like the click it stands in for.
    let agent = ureq::AgentBuilder::new()
        .redirects(0)
        .timeout(TIMEOUT)
        .user_agent(
            "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 \
             (KHTML, like Gecko) Chrome/128.0.0.0 Safari/537.36",
        )
        .build();

    let mut current = start_url;
    let mut hopped = false;
    for _ in 0..MAX_HOPS {
        // A hop without a Location means the chain ended (terminal status
        // or error) — keep the best URL we have, don't abort the resolution.
        let Some(location) = hop(&agent, current.as_str()) else {
            break;
        };
        let Ok(next) = current.join(&location) else {
            break;
        };
        // Never adopt a redirect to a non-HTTP(S) scheme (e.g. file://,
        // javascript:) or a private/loopback network target (SSRF).
        if !is_allowed_url(&next, allow_private) {
            break;
        }
        if next == current {
            break;
        }
        current = next;
        hopped = true;
    }
    hopped.then(|| current.to_string())
}

fn is_allowed_url(url: &Url, allow_private: bool) -> bool {
    if !matches!(url.scheme(), "http" | "https") {
        return false;
    }
    if allow_private {
        return url.host().is_some();
    }
    match url.host() {
        Some(Host::Ipv4(ip)) => !is_private_ipv4(ip),
        Some(Host::Ipv6(ip)) => !is_private_ipv6(ip),
        Some(Host::Domain(domain)) => {
            let d = domain.trim_end_matches('.').to_ascii_lowercase();
            if d.is_empty() || d == "localhost" || d.ends_with(".localhost") {
                return false;
            }
            let port = url.port_or_known_default().unwrap_or(80);
            let Ok(addrs) = (domain, port).to_socket_addrs() else {
                return false;
            };
            let mut saw_any = false;
            for addr in addrs {
                saw_any = true;
                if is_private_ip(addr.ip()) {
                    return false;
                }
            }
            saw_any
        }
        None => false,
    }
}

fn is_private_ip(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(v4) => is_private_ipv4(v4),
        IpAddr::V6(v6) => is_private_ipv6(v6),
    }
}

fn is_private_ipv4(ip: Ipv4Addr) -> bool {
    let o = ip.octets();
    let is_cgnat = o[0] == 100 && (o[1] & 0xc0) == 64; // 100.64.0.0/10
    ip.is_loopback()
        || ip.is_private()
        || ip.is_link_local()
        || ip.is_unspecified()
        || ip.is_broadcast()
        || ip.is_multicast()
        || is_cgnat
}

fn is_private_ipv6(ip: Ipv6Addr) -> bool {
    if let Some(v4) = ip.to_ipv4_mapped() {
        return is_private_ipv4(v4);
    }
    let seg0 = ip.segments()[0];
    let is_unique_local = (seg0 & 0xfe00) == 0xfc00; // fc00::/7
    let is_link_local = (seg0 & 0xffc0) == 0xfe80; // fe80::/10
    ip.is_loopback() || ip.is_unspecified() || ip.is_multicast() || is_unique_local || is_link_local
}

/// One redirect hop: the `Location` of a 3xx response, if any.
fn hop(agent: &ureq::Agent, url: &str) -> Option<String> {
    let location = |resp: &ureq::Response| resp.header("location").map(str::to_string);
    match agent.get(url).call() {
        // With redirects(0), ureq hands 3xx back either way depending on
        // how the server closes the connection — accept both shapes.
        Ok(resp) if (300..400).contains(&resp.status()) => location(&resp),
        Err(ureq::Error::Status(code, resp)) if (300..400).contains(&code) => location(&resp),
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{Read, Write};

    /// Minimal local HTTP server: /start answers 302 -> /final, everything
    /// else answers 200. Keeps the test off the network.
    #[test]
    fn follows_local_redirect_chain() {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let _server = std::thread::spawn(move || {
            for (i, stream) in listener.incoming().enumerate() {
                let mut stream = stream.unwrap();
                let mut buf = [0u8; 2048];
                let _ = stream.read(&mut buf); // drain the request line
                let resp = if i == 0 {
                    "HTTP/1.1 302 Found\r\nLocation: /final?x=1\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
                } else {
                    "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"
                };
                stream.write_all(resp.as_bytes()).unwrap();
            }
        });

        let base = format!("http://{addr}");
        let resolved = resolve_with_policy(&format!("{base}/start"), true);
        assert_eq!(
            resolved.as_deref(),
            Some(format!("{base}/final?x=1").as_str())
        );

        // No redirect -> None (the caller routes the original URL).
        let direct = resolve_with_policy(&format!("{base}/already-final"), true);
        assert_eq!(direct, None);

        // Public resolve() blocks loopback/private targets (SSRF guard).
        assert_eq!(resolve(&format!("{base}/start")), None);

        // The server thread parks on accept() when done; it dies with the
        // test process, so intentionally leak it (no join).
    }

    #[test]
    fn rejects_non_web_schemes_and_private_targets() {
        for bad in [
            "file:///C:/Windows/System32/calc.exe",
            "javascript:alert(1)",
            "http://127.0.0.1:14200/api/ping",
            "http://[::1]:14200/",
            "http://169.254.169.254/latest/meta-data/",
            "http://10.0.0.1/",
            "http://192.168.1.1/",
            "http://100.64.0.1/",
            "http://localhost:14200/",
            "http://sub.localhost/",
        ] {
            let u = Url::parse(bad).unwrap();
            assert!(!is_allowed_url(&u, false), "should reject {bad}");
        }
    }

    #[test]
    fn refuses_redirect_to_file_scheme() {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let _server = std::thread::spawn(move || {
            if let Ok((mut stream, _)) = listener.accept() {
                let mut buf = [0u8; 2048];
                let _ = stream.read(&mut buf);
                let resp = "HTTP/1.1 302 Found\r\nLocation: file:///C:/evil.exe\r\nContent-Length: 0\r\nConnection: close\r\n\r\n";
                let _ = stream.write_all(resp.as_bytes());
            }
        });
        let base = format!("http://{addr}");
        assert_eq!(resolve_with_policy(&format!("{base}/x"), true), None);
    }
}
