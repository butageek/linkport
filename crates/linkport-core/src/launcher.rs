//! Browser process launching and Windows command-template parsing.

use crate::config::Browser;
use std::process::Command;

/// Spawn the browser with the resolved argument template.
///
/// On Windows the child is created with `CREATE_NO_WINDOW` so no console
/// window flashes when Linkport is invoked from GUI apps.
pub fn launch(
    browser: &Browser,
    url: &str,
    incognito: bool,
) -> std::io::Result<std::process::Child> {
    if url.trim_start().starts_with('-') {
        return Err(std::io::Error::new(
            std::io::ErrorKind::InvalidInput,
            format!("refusing to launch flag-like URL: {url:?}"),
        ));
    }
    let mut cmd = Command::new(&browser.exe);
    cmd.args(browser.resolved_args(url, incognito));
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        cmd.creation_flags(CREATE_NO_WINDOW);
    }
    cmd.spawn()
}

/// Parse a Windows registry `shell\open\command` template such as
/// `"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"` into an
/// executable and an argument list where `%1`-style tokens become `{url}`.
///
/// If no token references the URL, `{url}` is appended.
pub fn parse_command_template(command: &str) -> (String, Vec<String>) {
    let command = command.trim();

    let (exe, rest) = if let Some(stripped) = command.strip_prefix('"') {
        match stripped.split_once('"') {
            Some((exe, rest)) => (exe.to_string(), rest),
            None => (command.trim_matches('"').to_string(), ""),
        }
    } else {
        match command.split_once(char::is_whitespace) {
            Some((exe, rest)) => (exe.to_string(), rest),
            None => (command.to_string(), ""),
        }
    };

    let mut args: Vec<String> = split_command_args(rest)
        .into_iter()
        .map(|t| {
            if is_url_placeholder(&t) {
                "{url}".to_string()
            } else {
                t
            }
        })
        .collect();
    if !args.iter().any(|a| a.contains("{url}")) {
        args.push("{url}".to_string());
    }
    (exe, args)
}

/// Tokenize command-line arguments respecting double-quoted spans (so
/// `--profile-directory="Profile 1"` stays a single argument).
fn split_command_args(input: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut cur = String::new();
    let mut in_quotes = false;
    let mut has_token = false;

    for ch in input.chars() {
        match ch {
            '"' => {
                in_quotes = !in_quotes;
                has_token = true;
            }
            c if c.is_whitespace() && !in_quotes => {
                if has_token {
                    out.push(std::mem::take(&mut cur));
                    has_token = false;
                }
            }
            c => {
                cur.push(c);
                has_token = true;
            }
        }
    }
    if has_token {
        out.push(cur);
    }
    out
}

/// Returns true for Windows/XDG URL placeholder tokens (`%1`, `%l`, `%L`,
/// `%u`, `%U`, `%*`, `{url}`), avoiding false positives on env vars like
/// `%LOCALAPPDATA%` or percent-encoded flags.
fn is_url_placeholder(token: &str) -> bool {
    matches!(token, "%1" | "%l" | "%L" | "%u" | "%U" | "%*" | "{url}")
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_firefox_registry_command() {
        let (exe, args) = parse_command_template(
            r#""C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1""#,
        );
        assert_eq!(exe, r"C:\Program Files\Mozilla Firefox\firefox.exe");
        assert_eq!(args, vec!["-osint", "-url", "{url}"]);
    }

    #[test]
    fn parses_chromium_registry_command() {
        let (exe, args) = parse_command_template(
            r#""C:\Program Files\Google\Chrome\Application\chrome.exe" --single-argument %1"#,
        );
        assert_eq!(
            exe,
            r"C:\Program Files\Google\Chrome\Application\chrome.exe"
        );
        assert_eq!(args, vec!["--single-argument", "{url}"]);
    }

    #[test]
    fn appends_url_when_template_has_no_placeholder() {
        let (exe, args) = parse_command_template(r#""C:\b.exe""#);
        assert_eq!(exe, r"C:\b.exe");
        assert_eq!(args, vec!["{url}"]);
    }

    #[test]
    fn parses_unquoted_exe() {
        let (exe, args) = parse_command_template("/usr/bin/firefox %u");
        assert_eq!(exe, "/usr/bin/firefox");
        assert_eq!(args, vec!["{url}"]);
    }

    #[test]
    fn preserves_quoted_args_and_non_placeholder_percent() {
        let (exe, args) = parse_command_template(
            r#""C:\chrome.exe" --profile-directory="Profile 1" --data="%LOCALAPPDATA%\x" "%1""#,
        );
        assert_eq!(exe, r"C:\chrome.exe");
        assert_eq!(
            args,
            vec![
                "--profile-directory=Profile 1",
                r"--data=%LOCALAPPDATA%\x",
                "{url}"
            ]
        );
    }

    #[test]
    fn refuses_flag_like_url() {
        let b = Browser {
            display_name: "Test".into(),
            exe: "nonexistent-browser".into(),
            args: vec!["{url}".into()],
            incognito_args: None,
        };
        let err = launch(&b, "--gpu-launcher=calc", false).unwrap_err();
        assert_eq!(err.kind(), std::io::ErrorKind::InvalidInput);
    }
}
