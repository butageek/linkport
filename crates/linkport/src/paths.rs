//! Well-known paths (config, token, event log) and the portal token.

use anyhow::Result;
use linkport_core::config::{self, Config};
use std::io::Write;
use std::path::PathBuf;

pub fn config_dir() -> PathBuf {
    dirs::config_dir()
        .unwrap_or_else(std::env::temp_dir)
        .join("linkport")
}

pub fn config_path() -> PathBuf {
    config_dir().join("config.toml")
}

pub fn events_path() -> PathBuf {
    config_dir().join("events.jsonl")
}

pub fn token_path() -> PathBuf {
    config_dir().join("token")
}

/// Pause-routing flag: a plain file whose presence puts the hot path into
/// "send everything to the default browser" mode. Checked by every open,
/// so toggling takes effect instantly — even mid-portal-restart.
pub fn pause_flag_path() -> PathBuf {
    config_dir().join("paused.flag")
}

/// Transcript of the last in-place update started by the daemon (the
/// installer's output); the tray points here when an update did not
/// complete.
pub fn update_log_path() -> PathBuf {
    config_dir().join("update.log")
}

pub fn is_paused() -> bool {
    pause_flag_path().exists()
}

pub fn set_paused(paused: bool) -> std::io::Result<()> {
    if paused {
        if let Some(parent) = pause_flag_path().parent() {
            std::fs::create_dir_all(parent)?;
        }
        std::fs::File::create(pause_flag_path())?;
    } else {
        match std::fs::remove_file(pause_flag_path()) {
            Ok(()) => {}
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
            Err(e) => return Err(e),
        }
    }
    Ok(())
}

/// Load `config.toml`, returning `Config::default()` only when the file does
/// not exist yet. Parse errors and other I/O errors are propagated so callers
/// never silently overwrite a broken config with empty defaults.
pub fn load_config() -> Result<Config, config::LoadError> {
    match config::load(&config_path()) {
        Ok(cfg) => Ok(cfg),
        Err(config::LoadError::Io(e)) if e.kind() == std::io::ErrorKind::NotFound => {
            Ok(Config::default())
        }
        Err(e) => Err(e),
    }
}

/// Best-effort config load for non-mutating paths (e.g. discovering the
/// configured portal port on startup). Logs parse errors to stderr.
pub fn load_or_default() -> Config {
    match load_config() {
        Ok(cfg) => cfg,
        Err(e) => {
            eprintln!("linkport: failed to load {}: {e}", config_path().display());
            Config::default()
        }
    }
}

/// Load the portal token, creating one on first use (24 random bytes, hex).
pub fn ensure_token() -> Result<String> {
    if let Ok(existing) = std::fs::read_to_string(token_path()) {
        let token = existing.trim().to_string();
        if !token.is_empty() {
            return Ok(token);
        }
    }
    let mut bytes = [0u8; 24];
    getrandom::getrandom(&mut bytes).map_err(|e| anyhow::anyhow!("rng failure: {e}"))?;
    let token: String = bytes.iter().map(|b| format!("{b:02x}")).collect();

    let path = token_path();
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent)?;
    }
    let mut f = create_private_file(&path)?;
    f.write_all(token.as_bytes())?;
    Ok(token)
}

#[cfg(unix)]
fn create_private_file(path: &std::path::Path) -> std::io::Result<std::fs::File> {
    use std::os::unix::fs::OpenOptionsExt;
    std::fs::OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(true)
        .mode(0o600)
        .open(path)
}

#[cfg(not(unix))]
fn create_private_file(path: &std::path::Path) -> std::io::Result<std::fs::File> {
    std::fs::File::create(path)
}
