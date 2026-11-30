//! Append-only JSONL event log used for the portal's history view.

use crate::engine::Outcome;
use chrono::Local;
use serde::{Deserialize, Serialize};
use std::collections::VecDeque;
use std::fs::{self, OpenOptions};
use std::io::{BufRead, BufReader, Write};
use std::path::Path;

/// Compact the event log once it grows past 2 MiB, keeping the newest 2,000
/// entries so reads stay fast and disk usage stays bounded.
const COMPACT_THRESHOLD_BYTES: u64 = 2 * 1024 * 1024;
const COMPACT_KEEP_EVENTS: usize = 2_000;

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Event {
    /// RFC 3339 local timestamp.
    pub timestamp: String,
    /// The URL that was opened (after redirect resolution, if any).
    pub url: String,
    pub host: Option<String>,
    pub outcome: Outcome,
    /// The originally clicked URL when redirect resolution moved it to a
    /// different final destination (trackers, shorteners).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub origin_url: Option<String>,
    /// Set when routing or launching failed; shown in the portal history.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub error: Option<String>,
}

impl Event {
    pub fn new(url: impl Into<String>, host: Option<String>, outcome: Outcome) -> Self {
        Self {
            timestamp: Local::now().to_rfc3339(),
            url: url.into(),
            host,
            outcome,
            origin_url: None,
            error: None,
        }
    }
}

pub fn append(path: &Path, event: &Event) -> std::io::Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)?;
    }
    let mut line = serde_json::to_string(event).map_err(std::io::Error::other)?;
    line.push('\n');
    let mut f = OpenOptions::new().create(true).append(true).open(path)?;
    f.write_all(line.as_bytes())?;
    if f.metadata()
        .is_ok_and(|m| m.len() > COMPACT_THRESHOLD_BYTES)
    {
        drop(f);
        let _ = compact(path, COMPACT_KEEP_EVENTS);
    }
    Ok(())
}

/// Rewrite the log keeping only the newest `keep` valid lines. Best-effort;
/// leaves the existing file untouched on failure.
fn compact(path: &Path, keep: usize) -> std::io::Result<()> {
    let mut recent = read_recent(path, keep);
    recent.reverse(); // back to chronological order
    let tmp_name = format!(
        ".{}.{}.tmp",
        path.file_name()
            .and_then(|s| s.to_str())
            .unwrap_or("events.jsonl"),
        std::process::id(),
    );
    let tmp = path.with_file_name(tmp_name);
    let mut out = String::new();
    for ev in &recent {
        if let Ok(line) = serde_json::to_string(ev) {
            out.push_str(&line);
            out.push('\n');
        }
    }
    fs::write(&tmp, out)?;
    if let Err(e) = replace_file(&tmp, path) {
        let _ = fs::remove_file(&tmp);
        return Err(e);
    }
    Ok(())
}

#[cfg(not(windows))]
fn replace_file(from: &Path, to: &Path) -> std::io::Result<()> {
    fs::rename(from, to)
}

#[cfg(windows)]
fn replace_file(from: &Path, to: &Path) -> std::io::Result<()> {
    use std::os::windows::ffi::OsStrExt;
    const MOVEFILE_REPLACE_EXISTING: u32 = 0x1;
    extern "system" {
        fn MoveFileExW(
            lp_existing_file_name: *const u16,
            lp_new_file_name: *const u16,
            dw_flags: u32,
        ) -> i32;
    }
    let src: Vec<u16> = from
        .as_os_str()
        .encode_wide()
        .chain(std::iter::once(0))
        .collect();
    let dst: Vec<u16> = to
        .as_os_str()
        .encode_wide()
        .chain(std::iter::once(0))
        .collect();
    let ok = unsafe { MoveFileExW(src.as_ptr(), dst.as_ptr(), MOVEFILE_REPLACE_EXISTING) };
    if ok == 0 {
        Err(std::io::Error::last_os_error())
    } else {
        Ok(())
    }
}

/// Read the most recent `limit` events, newest first. Corrupt or non-UTF-8
/// lines are skipped without truncating newer entries. Returns an empty vec
/// when the log does not exist yet or `limit == 0`.
pub fn read_recent(path: &Path, limit: usize) -> Vec<Event> {
    if limit == 0 {
        return Vec::new();
    }
    let Ok(f) = fs::File::open(path) else {
        return Vec::new();
    };
    let mut reader = BufReader::new(f);
    let mut ring: VecDeque<Event> = VecDeque::with_capacity(limit);
    let mut buf = Vec::new();
    loop {
        buf.clear();
        match reader.read_until(b'\n', &mut buf) {
            Ok(0) => break,
            Ok(_) => {
                if let Ok(line) = std::str::from_utf8(&buf) {
                    if let Ok(ev) = serde_json::from_str::<Event>(line) {
                        if ring.len() == limit {
                            ring.pop_front();
                        }
                        ring.push_back(ev);
                    }
                }
            }
            Err(_) => break,
        }
    }
    let mut events: Vec<Event> = ring.into_iter().collect();
    events.reverse(); // newest first
    events
}

#[cfg(test)]
mod tests {
    use super::*;

    fn path(name: &str) -> std::path::PathBuf {
        std::env::temp_dir().join(format!(
            "linkport-events-{name}-{}.jsonl",
            std::process::id()
        ))
    }

    #[test]
    fn append_and_read_recent() {
        let p = path("basic");
        let _ = fs::remove_file(&p);

        for i in 0..5 {
            append(
                &p,
                &Event::new(
                    format!("https://example.com/{i}"),
                    Some("example.com".into()),
                    Outcome::Default {
                        target: "ff".into(),
                    },
                ),
            )
            .unwrap();
        }
        let recent = read_recent(&p, 3);
        assert_eq!(recent.len(), 3);
        assert_eq!(recent[0].url, "https://example.com/4", "newest first");
        assert_eq!(recent[2].url, "https://example.com/2");
        let _ = fs::remove_file(&p);
    }

    #[test]
    fn read_missing_file_is_empty() {
        assert!(read_recent(path("missing").as_path(), 10).is_empty());
    }

    #[test]
    fn skips_invalid_utf8_without_dropping_newer_events() {
        let p = path("utf8");
        let _ = fs::remove_file(&p);
        let mut f = OpenOptions::new()
            .create(true)
            .write(true)
            .truncate(true)
            .open(&p)
            .unwrap();
        f.write_all(b"\xff\xfe not utf8\n").unwrap();
        drop(f);
        append(
            &p,
            &Event::new(
                "https://after.example.com",
                Some("after.example.com".into()),
                Outcome::NoMatch,
            ),
        )
        .unwrap();
        let recent = read_recent(&p, 10);
        assert_eq!(recent.len(), 1);
        assert_eq!(recent[0].url, "https://after.example.com");
        let _ = fs::remove_file(&p);
    }
}
