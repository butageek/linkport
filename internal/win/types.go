package win

// DiscoveredBrowser is a browser entry read from the Windows registry.
type DiscoveredBrowser struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Command     string `json:"command"`
}

// SameWindowsPath compares Windows paths case-insensitively and slash-agnostically.
func SameWindowsPath(a, b string) bool {
	return normWinPath(a) == normWinPath(b)
}

func normWinPath(s string) string {
	out := make([]byte, 0, len(s))
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\t' || s[start] == '\r' || s[start] == '\n') {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\t' || s[end-1] == '\r' || s[end-1] == '\n') {
		end--
	}
	for i := start; i < end; i++ {
		c := s[i]
		if c == '/' {
			c = '\\'
		} else if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out = append(out, c)
	}
	return string(out)
}
