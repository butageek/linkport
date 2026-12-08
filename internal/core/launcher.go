package core

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"unicode"
)

// ErrFlagLikeURL is returned when Launch refuses a URL starting with '-'.
var ErrFlagLikeURL = errors.New("refusing to launch flag-like URL")

// Launch spawns the browser with the resolved argument template.
// On Windows the child is created with CREATE_NO_WINDOW so no console flashes.
func Launch(browser Browser, rawURL string, incognito bool) (*exec.Cmd, error) {
	if strings.HasPrefix(strings.TrimLeftFunc(rawURL, unicode.IsSpace), "-") {
		return nil, fmt.Errorf("%w: %q", ErrFlagLikeURL, rawURL)
	}
	cmd := exec.Command(browser.Exe, browser.ResolvedArgs(rawURL, incognito)...)
	configureChildCmd(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return cmd, nil
}

// ParseCommandTemplate parses a Windows registry shell\open\command template
// such as `"C:\Program Files\Mozilla Firefox\firefox.exe" -osint -url "%1"`
// into an executable and argument list with %1-style tokens replaced by {url}.
func ParseCommandTemplate(command string) (string, []string) {
	command = strings.TrimSpace(command)
	var exe, rest string
	if strings.HasPrefix(command, `"`) {
		stripped := command[1:]
		if before, after, ok := strings.Cut(stripped, `"`); ok {
			exe, rest = before, after
		} else {
			exe = strings.Trim(command, `"`)
		}
	} else {
		idx := strings.IndexFunc(command, unicode.IsSpace)
		if idx >= 0 {
			exe, rest = command[:idx], command[idx:]
		} else {
			exe = command
		}
	}

	rawArgs := splitCommandArgs(rest)
	args := make([]string, 0, len(rawArgs)+1)
	hasURL := false
	for _, tok := range rawArgs {
		if isURLPlaceholder(tok) {
			tok = "{url}"
		}
		if strings.Contains(tok, "{url}") {
			hasURL = true
		}
		args = append(args, tok)
	}
	if !hasURL {
		args = append(args, "{url}")
	}
	return exe, args
}

func splitCommandArgs(input string) []string {
	var out []string
	var cur strings.Builder
	inQuotes := false
	hasToken := false

	for _, ch := range input {
		switch {
		case ch == '"':
			inQuotes = !inQuotes
			hasToken = true
		case unicode.IsSpace(ch) && !inQuotes:
			if hasToken {
				out = append(out, cur.String())
				cur.Reset()
				hasToken = false
			}
		default:
			cur.WriteRune(ch)
			hasToken = true
		}
	}
	if hasToken {
		out = append(out, cur.String())
	}
	return out
}

func isURLPlaceholder(token string) bool {
	switch token {
	case "%1", "%l", "%L", "%u", "%U", "%*", "{url}":
		return true
	default:
		return false
	}
}
