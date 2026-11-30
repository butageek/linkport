//! The app itself: GUI-subsystem (windowless) entry point.
//!
//! Invocations:
//! - `linkport.exe "<url>"` — the OS-facing URL handler registered in the
//!   registry's shell open command. No console window ever flashes;
//!   failures are recorded in the event log and shown in the portal.
//! - `linkport.exe serve`  — start the portal daemon (used by the login
//!   auto-start entry, so nothing flashes at sign-in either).
//! - `linkport.exe` (no arguments) — double-click / Start Menu launch:
//!   start the daemon, or open the portal if one is already running. This
//!   is how the daemon comes back after a tray Quit.
//! - `linkport.exe restart` — internal: spawned by the exiting daemon on a
//!   tray Restart. Waits out the port release, then becomes the daemon.
//!
//! Terminal/debug workflows live in the sibling `linkport-cli.exe`.

#![cfg_attr(windows, windows_subsystem = "windows")]

fn main() {
    let arg = std::env::args().nth(1).unwrap_or_default();
    let arg = arg.trim();
    if arg.is_empty() || arg == "serve" {
        start_daemon();
        return;
    }
    if arg == "restart" {
        // The previous daemon is still tearing down its listener; wait until
        // the port is actually free (up to 6s) instead of a fixed sleep.
        let port = linkport::paths::load_or_default().portal.port;
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(6);
        while std::net::TcpStream::connect(("127.0.0.1", port)).is_ok()
            && std::time::Instant::now() < deadline
        {
            std::thread::sleep(std::time::Duration::from_millis(100));
        }
        start_daemon();
        return;
    }
    let _ = linkport::open::open_url(arg);
}

/// Launched bare: become the daemon unless another Linkport daemon is already
/// listening on the configured port — in that case surface the portal (the
/// daemon may only be missing its tray icon, e.g. after an Explorer restart).
fn start_daemon() {
    let port = linkport::paths::load_or_default().portal.port;
    if linkport::portal::is_linkport_daemon(port) {
        // Repair a registration left pointing at a moved/deleted install
        // even when another daemon owns the port (serve() heals on the
        // daemon-start path below; this is the only path that skips it).
        #[cfg(windows)]
        {
            let moved = linkport::portal::heal_windows_registration();
            if moved {
                if let Some(main_exe) = linkport::main_binary_path() {
                    let _ = linkport_win::shortcut::refresh_start_menu_shortcut(&main_exe);
                }
            }
        }
        if let Ok(token) = linkport::paths::ensure_token() {
            linkport::portal::open_portal_url(&linkport::portal::AppState::new(token, port));
        }
        return;
    }
    let _ = linkport::portal::serve(None, false);

    // A tray Restart shut this daemon down: hand off to a fresh copy.
    #[cfg(windows)]
    if linkport::tray::restart_requested() {
        if let Ok(exe) = std::env::current_exe() {
            use std::os::windows::process::CommandExt;
            const DETACHED_PROCESS: u32 = 0x0000_0008;
            let _ = std::process::Command::new(exe)
                .arg("restart")
                .creation_flags(DETACHED_PROCESS)
                .spawn();
        }
    }
}
