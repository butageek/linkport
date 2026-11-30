//! JSON API handlers.

use crate::{paths, portal::AppState};
use axum::extract::{Query, State};
use axum::http::StatusCode;
use axum::Json;
use linkport_core::engine::Decision;
use linkport_core::event::{self, Event};
use linkport_core::{config, launcher};
use serde::Deserialize;
use serde_json::{json, Value};

/// Unauthenticated liveness probe (used by the SPA's token gate and by
/// `linkport.exe` to verify a listener on the portal port is actually Linkport).
pub async fn ping() -> Json<Value> {
    Json(json!({ "ok": true, "app": "linkport", "version": env!("CARGO_PKG_VERSION") }))
}

pub async fn status(State(state): State<AppState>) -> Json<Value> {
    let cfg = paths::load_or_default();
    let update = state.snapshot_update();
    Json(json!({
        "version": env!("CARGO_PKG_VERSION"),
        "registered": linkport_win::is_registered(),
        "handler_ok": linkport_win::handler_ok(),
        "paused": paths::is_paused(),
        "autostart": linkport_win::autostart::is_enabled(),
        "config_path": paths::config_path().display().to_string(),
        "portal_url": crate::portal::portal_url_string(&state),
        "default_browser": cfg.default_browser,
        "rules_count": cfg.rules.len(),
        "browsers_count": cfg.browsers.len(),
        "update": update,
        "installing": crate::update::is_installing(),
    }))
}

pub async fn get_config() -> Result<Json<config::Config>, (StatusCode, String)> {
    paths::load_config()
        .map(Json)
        .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))
}

pub async fn put_config(
    Json(mut cfg): Json<config::Config>,
) -> Result<Json<Value>, (StatusCode, String)> {
    cfg.default_browser = resolve_default(&cfg);
    let warnings = config::validate(&cfg);
    config::save(&paths::config_path(), &cfg)
        .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
    Ok(Json(
        json!({ "ok": true, "warnings": warnings, "config": cfg }),
    ))
}

/// The default browser never dangles: keep a valid choice, else adopt the
/// system default browser when it is among the configured ones, else the
/// first configured browser. `None` only when no browsers are configured.
/// (On the first save this pre-selects the user's current system default.)
fn resolve_default(cfg: &config::Config) -> Option<String> {
    if let Some(d) = &cfg.default_browser {
        if cfg.browsers.contains_key(d) {
            return Some(d.clone());
        }
    }
    if let Some(sys) = linkport_win::system_default_exe() {
        if let Some((id, _)) = cfg.browsers.iter().find(|(_, b)| same_exe(&b.exe, &sys)) {
            return Some(id.clone());
        }
    }
    cfg.browsers.iter().next().map(|(id, _)| id.clone())
}

/// Case-insensitive Windows exe-path comparison, slash-style agnostic.
fn same_exe(a: &str, b: &str) -> bool {
    let norm = |s: &str| s.trim().replace('/', "\\").to_lowercase();
    norm(a) == norm(b)
}

pub async fn browsers() -> Json<Value> {
    let cfg = paths::load_or_default();
    let configured: Vec<Value> = cfg
        .browsers
        .iter()
        .map(|(id, b)| json!({ "id": id, "browser": b }))
        .collect();
    let discovered: Vec<Value> = linkport_win::discover_browsers()
        .into_iter()
        .map(|d| {
            let (exe, args) = launcher::parse_command_template(&d.command);
            json!({
                "name": d.name,
                "display_name": d.display_name,
                "command": d.command,
                "suggested": { "exe": exe, "args": args },
            })
        })
        .collect();
    Json(json!({ "configured": configured, "discovered": discovered }))
}

#[derive(Deserialize)]
pub struct TestBody {
    pub url: String,
}

pub async fn test_url(Json(body): Json<TestBody>) -> Result<Json<Decision>, (StatusCode, String)> {
    let cfg =
        paths::load_config().map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
    let url = body.url;
    let decision = tokio::task::spawn_blocking(move || crate::open::decide(&cfg, &url))
        .await
        .map_err(|e| (StatusCode::INTERNAL_SERVER_ERROR, e.to_string()))?;
    Ok(Json(decision))
}

#[derive(Deserialize)]
pub struct EventsParams {
    pub limit: Option<usize>,
}

pub async fn events(Query(p): Query<EventsParams>) -> Json<Vec<Event>> {
    Json(event::read_recent(
        &paths::events_path(),
        p.limit.unwrap_or(50).min(500),
    ))
}

/// Clear the history log. The next routed link recreates the file.
pub async fn clear_events() -> Json<Value> {
    match std::fs::remove_file(paths::events_path()) {
        Ok(()) => Json(json!({ "ok": true })),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Json(json!({ "ok": true })),
        Err(e) => Json(json!({ "ok": false, "detail": e.to_string() })),
    }
}

pub async fn register() -> Json<Value> {
    let handler = crate::default_handler_command();
    let result = linkport_win::register(&handler).map(|()| {
        format!(
            "Registered with handler: {handler}. Now set Linkport as the \
             default for HTTP/HTTPS in Windows Settings > Apps > Default apps > Linkport."
        )
    });
    match result {
        Ok(detail) => Json(json!({ "ok": true, "detail": detail })),
        Err(detail) => Json(json!({ "ok": false, "detail": detail })),
    }
}

pub async fn unregister() -> Json<Value> {
    match linkport_win::unregister() {
        Ok(()) => Json(json!({ "ok": true, "detail": "Unregistered." })),
        Err(e) => Json(json!({ "ok": false, "detail": e })),
    }
}

/// Run an update check on demand (Settings > "Check now"; mirrors the
/// tray menu action). Blocking network I/O runs off the async runtime.
pub async fn check_update(State(state): State<AppState>) -> Json<Value> {
    let result = tokio::task::spawn_blocking(crate::update::check)
        .await
        .unwrap_or_else(|e| {
            crate::update::UpdateCheck::failed(
                env!("CARGO_PKG_VERSION"),
                format!("check task failed: {e}"),
            )
        });
    state.store_update(result.clone());
    #[cfg(windows)]
    crate::tray::notify_update_checked();
    Json(json!({ "ok": true, "update": result }))
}

/// Start the in-place upgrade (Settings > "Install now"; the tray's install
/// item): the official installer is spawned, stops this daemon at its
/// replace step and relaunches it — see `update::install_in_background`.
pub async fn install_update(State(state): State<AppState>) -> Json<Value> {
    match crate::update::install_in_background(&state) {
        Ok(()) => Json(json!({ "ok": true })),
        Err(detail) => Json(json!({ "ok": false, "detail": detail })),
    }
}

/// Graceful shutdown — the tray's Quit, over HTTP, so `linkport-cli stop`
/// (and the installer behind it) can end the daemon cleanly instead of
/// leaving a ghost tray icon behind a killed process.
pub async fn quit(State(state): State<AppState>) -> Json<Value> {
    let _ = state.quit.send(true);
    Json(json!({ "ok": true }))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn browsers(ids: &[&str]) -> std::collections::BTreeMap<String, config::Browser> {
        ids.iter()
            .map(|id| {
                (
                    id.to_string(),
                    config::Browser {
                        display_name: id.to_string(),
                        exe: format!(r"C:\Apps\{id}.exe"),
                        args: vec!["{url}".into()],
                        incognito_args: None,
                    },
                )
            })
            .collect()
    }

    #[test]
    fn resolve_keeps_valid_default() {
        let cfg = config::Config {
            browsers: browsers(&["brave", "chrome"]),
            default_browser: Some("chrome".into()),
            ..Default::default()
        };
        assert_eq!(resolve_default(&cfg).as_deref(), Some("chrome"));
    }

    #[test]
    fn resolve_ghost_or_missing_default_falls_back_to_first() {
        let mut cfg = config::Config {
            browsers: browsers(&["brave", "chrome"]),
            default_browser: Some("ghost".into()),
            ..Default::default()
        };
        assert_eq!(resolve_default(&cfg).as_deref(), Some("brave"));

        cfg.default_browser = None;
        assert_eq!(
            resolve_default(&cfg).as_deref(),
            Some("brave"),
            "no system default detectable on this host -> first configured"
        );
    }

    #[test]
    fn resolve_no_browsers_stays_none() {
        let cfg = config::Config::default();
        assert_eq!(resolve_default(&cfg), None);
    }

    #[test]
    fn same_exe_matches_case_and_slashes() {
        assert!(same_exe(
            r"C:\Program Files\Google\Chrome\Application\chrome.exe",
            "c:/program files/google/chrome/application/CHROME.exe "
        ));
        assert!(!same_exe(r"C:\a\chrome.exe", r"C:\a\msedge.exe"));
    }
}
