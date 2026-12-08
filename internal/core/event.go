package core

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"
)

const (
	compactThresholdBytes = 2 * 1024 * 1024
	compactKeepEvents     = 2000
)

// Event is one entry in events.jsonl.
type Event struct {
	Timestamp string  `json:"timestamp"`
	URL       string  `json:"url"`
	Host      string  `json:"host,omitempty"`
	Outcome   Outcome `json:"outcome"`
	OriginURL string  `json:"origin_url,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// NewEvent creates a timestamped Event with local RFC3339 time.
func NewEvent(rawURL, host string, outcome Outcome) Event {
	return Event{
		Timestamp: time.Now().Format(time.RFC3339),
		URL:       rawURL,
		Host:      host,
		Outcome:   outcome,
	}
}

// AppendEvent appends a JSON line to path and compacts the log when it exceeds 2 MiB.
func AppendEvent(path string, ev Event) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(line)
	var size int64
	if info, statErr := f.Stat(); statErr == nil {
		size = info.Size()
	}
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if size > compactThresholdBytes {
		_ = compactEvents(path, compactKeepEvents)
	}
	return nil
}

func compactEvents(path string, keep int) error {
	recent := ReadRecentEvents(path, keep)
	// Reverse back to chronological order.
	for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
		recent[i], recent[j] = recent[j], recent[i]
	}
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	if base == "" || base == "." {
		base = "events.jsonl"
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.%d.tmp", base, os.Getpid()))
	var buf bytes.Buffer
	for _, ev := range recent {
		if line, err := json.Marshal(ev); err == nil {
			buf.Write(line)
			buf.WriteByte('\n')
		}
	}
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := replaceFile(tmp, path, false); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ReadRecentEvents returns the newest limit events, newest first.
// Invalid UTF-8 or corrupt JSON lines are skipped without truncating newer entries.
func ReadRecentEvents(path string, limit int) []Event {
	if limit <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	reader := bufio.NewReader(f)
	ring := make([]Event, 0, min(limit, 128))
	start := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && utf8.Valid(line) {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var ev Event
				if json.Unmarshal(trimmed, &ev) == nil && ev.URL != "" {
					if len(ring) < limit {
						ring = append(ring, ev)
					} else {
						ring[start] = ev
						start = (start + 1) % limit
					}
				}
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			break
		}
	}
	if len(ring) == 0 {
		return nil
	}
	out := make([]Event, len(ring))
	if len(ring) < limit {
		for i := range ring {
			out[i] = ring[len(ring)-1-i]
		}
	} else {
		for i := range limit {
			idx := (start - 1 - i + limit) % limit
			out[i] = ring[idx]
		}
	}
	return out
}
