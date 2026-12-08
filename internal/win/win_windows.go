//go:build windows

package win

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/butageek/linkport/internal/core"
	"golang.org/x/sys/windows/registry"
)

const (
	appRegPath      = `Software\Clients\StartMenuInternet\Linkport`
	progID          = "Linkport.URL"
	openCommandPath = `Software\Classes\Linkport.URL\shell\open\command`
	runKeyPath      = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName    = "Linkport"
	shortcutName    = "Linkport.lnk"
	createNoWindow  = 0x08000000
)

func iconSource(openCommand string) string {
	exe, _ := core.ParseCommandTemplate(openCommand)
	return exe + ",0"
}

func createSetDefault(subkey, value string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, subkey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue("", value)
}

// Register registers Linkport as a per-user (HKCU) default-browser candidate.
func Register(openCommand string) error {
	icon := iconSource(openCommand)

	// 1. Protocol ProgId: HKCU\Software\Classes\Linkport.URL
	prog, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+progID, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	err = prog.SetStringValue("URL Protocol", "")
	prog.Close()
	if err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	if err := createSetDefault(openCommandPath, openCommand); err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	if err := createSetDefault(`Software\Classes\`+progID+`\DefaultIcon`, icon); err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}

	// 2. StartMenuInternet client with URL capabilities
	if err := createSetDefault(appRegPath, "Linkport"); err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	if err := createSetDefault(appRegPath+`\shell\open\command`, openCommand); err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	if err := createSetDefault(appRegPath+`\DefaultIcon`, icon); err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	caps, _, err := registry.CreateKey(registry.CURRENT_USER, appRegPath+`\Capabilities`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	err = caps.SetStringValue("ApplicationName", "Linkport")
	if err == nil {
		err = caps.SetStringValue("ApplicationDescription", "Rule-based browser router")
	}
	caps.Close()
	if err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}

	urlAssoc, _, err := registry.CreateKey(registry.CURRENT_USER, appRegPath+`\Capabilities\URLAssociations`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	err = urlAssoc.SetStringValue("http", progID)
	if err == nil {
		err = urlAssoc.SetStringValue("https", progID)
	}
	urlAssoc.Close()
	if err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}

	// 3. Announce in RegisteredApplications
	regApps, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\RegisteredApplications`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	defer regApps.Close()
	if err := regApps.SetStringValue("Linkport", appRegPath+`\Capabilities`); err != nil {
		return fmt.Errorf("registry write failed: %w", err)
	}
	return nil
}

// Unregister removes Linkport's HKCU browser registration.
func Unregister() error {
	_ = deleteKeyTree(registry.CURRENT_USER, appRegPath)
	_ = deleteKeyTree(registry.CURRENT_USER, `Software\Classes\`+progID)
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\RegisteredApplications`, registry.SET_VALUE); err == nil {
		_ = k.DeleteValue("Linkport")
		k.Close()
	}
	return nil
}

func deleteKeyTree(root registry.Key, path string) error {
	k, err := registry.OpenKey(root, path, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return err
	}
	names, _ := k.ReadSubKeyNames(-1)
	k.Close()
	for _, name := range names {
		_ = deleteKeyTree(root, path+`\`+name)
	}
	return registry.DeleteKey(root, path)
}

func IsRegistered() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, appRegPath+`\Capabilities\URLAssociations`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

func RegisteredHandler() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, openCommandPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	val, _, err := k.GetStringValue("")
	if err != nil {
		return ""
	}
	return val
}

func HandlerOK() bool {
	if !IsRegistered() {
		return true
	}
	cmd := RegisteredHandler()
	if cmd == "" {
		return false
	}
	exe, _ := core.ParseCommandTemplate(cmd)
	_, err := os.Stat(exe)
	return err == nil
}

// RepairHandler updates registered handler values in place without creating or
// deleting keys so Windows' hashed UserChoice survives.
func RepairHandler(openCommand string) error {
	icon := iconSource(openCommand)
	required := [][2]string{
		{openCommandPath, openCommand},
		{appRegPath + `\shell\open\command`, openCommand},
	}
	optional := [][2]string{
		{`Software\Classes\` + progID + `\DefaultIcon`, icon},
		{appRegPath + `\DefaultIcon`, icon},
	}
	for _, kv := range required {
		k, err := registry.OpenKey(registry.CURRENT_USER, kv[0], registry.SET_VALUE)
		if err != nil {
			return fmt.Errorf("handler repair failed for %s: %w", kv[0], err)
		}
		err = k.SetStringValue("", kv[1])
		k.Close()
		if err != nil {
			return fmt.Errorf("handler repair failed for %s: %w", kv[0], err)
		}
	}
	for _, kv := range optional {
		if k, err := registry.OpenKey(registry.CURRENT_USER, kv[0], registry.SET_VALUE); err == nil {
			_ = k.SetStringValue("", kv[1])
			k.Close()
		}
	}
	return nil
}

// DiscoverBrowsers scans HKCU/HKLM/WOW6432Node StartMenuInternet keys.
func DiscoverBrowsers() []DiscoveredBrowser {
	hives := []struct {
		hive registry.Key
		path string
	}{
		{registry.CURRENT_USER, `Software\Clients\StartMenuInternet`},
		{registry.LOCAL_MACHINE, `SOFTWARE\Clients\StartMenuInternet`},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Clients\StartMenuInternet`},
	}
	var out []DiscoveredBrowser
	seen := make(map[string]struct{})

	for _, h := range hives {
		k, err := registry.OpenKey(h.hive, h.path, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()

		for _, name := range names {
			if strings.EqualFold(name, "Linkport") {
				continue
			}
			cmdKey, err := registry.OpenKey(h.hive, h.path+`\`+name+`\shell\open\command`, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			command, _, err := cmdKey.GetStringValue("")
			cmdKey.Close()
			if err != nil || strings.TrimSpace(command) == "" {
				continue
			}

			displayName := name
			if clientKey, err := registry.OpenKey(h.hive, h.path+`\`+name, registry.QUERY_VALUE); err == nil {
				if v, _, err := clientKey.GetStringValue(""); err == nil && strings.TrimSpace(v) != "" {
					displayName = strings.TrimSpace(v)
				}
				clientKey.Close()
			}

			dedupKey := strings.ToLower(name) + "\x00" + strings.ToLower(command)
			if _, exists := seen[dedupKey]; exists {
				continue
			}
			seen[dedupKey] = struct{}{}
			out = append(out, DiscoveredBrowser{
				Name:        name,
				DisplayName: displayName,
				Command:     command,
			})
		}
	}
	return out
}

// SystemDefaultExe resolves the executable of the current per-user HTTP default browser.
func SystemDefaultExe() string {
	uc, err := registry.OpenKey(
		registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Explorer\UrlAssociations\http\UserChoice`,
		registry.QUERY_VALUE,
	)
	if err != nil {
		return ""
	}
	prog, _, err := uc.GetStringValue("ProgId")
	uc.Close()
	if err != nil || prog == "" {
		return ""
	}

	var cmd string
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Classes\`+prog+`\shell\open\command`, registry.QUERY_VALUE); err == nil {
		cmd, _, _ = k.GetStringValue("")
		k.Close()
	}
	if cmd == "" {
		if k, err := registry.OpenKey(registry.CLASSES_ROOT, prog+`\shell\open\command`, registry.QUERY_VALUE); err == nil {
			cmd, _, _ = k.GetStringValue("")
			k.Close()
		}
	}
	if cmd == "" {
		return ""
	}
	exe, _ := core.ParseCommandTemplate(cmd)
	return exe
}

func EnableAutoStart(command string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open/create Run key: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue(runValueName, command); err != nil {
		return fmt.Errorf("write Run value: %w", err)
	}
	return nil
}

func DisableAutoStart() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open Run key: %w", err)
	}
	defer k.Close()
	_ = k.DeleteValue(runValueName)
	return nil
}

func runValue() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue(runValueName)
	if err != nil {
		return ""
	}
	return v
}

func IsAutoStartEnabled() bool {
	cmd := runValue()
	if cmd == "" {
		return false
	}
	exe, _ := core.ParseCommandTemplate(cmd)
	_, err := os.Stat(exe)
	return err == nil
}

func RepairStaleAutoStart(currentCommand string) (bool, error) {
	existing := runValue()
	if existing == "" {
		return false, nil
	}
	exe, _ := core.ParseCommandTemplate(existing)
	if _, err := os.Stat(exe); err == nil {
		return false, nil
	}
	if err := EnableAutoStart(currentCommand); err != nil {
		return false, err
	}
	return true, nil
}

func EnsureStartMenuShortcut(target string) error {
	return writeStartMenuShortcut(target, false)
}

func RefreshStartMenuShortcut(target string) error {
	return writeStartMenuShortcut(target, true)
}

func writeStartMenuShortcut(target string, force bool) error {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return fmt.Errorf("APPDATA not available")
	}
	lnk := filepath.Join(appData, `Microsoft\Windows\Start Menu\Programs`, shortcutName)
	if !force {
		if _, err := os.Stat(lnk); err == nil {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(lnk), 0o755); err != nil {
		return fmt.Errorf("create Start Menu dir: %w", err)
	}
	workdir := filepath.Dir(target)
	icon := target + ",0"
	script := fmt.Sprintf(
		"$s = New-Object -ComObject WScript.Shell; "+
			"$l = $s.CreateShortcut(%s); "+
			"$l.TargetPath = %s; "+
			"$l.Arguments = 'serve'; "+
			"$l.WorkingDirectory = %s; "+
			"$l.IconLocation = %s; "+
			"$l.Description = 'Linkport browser router'; "+
			"$l.Save()",
		psStr(lnk), psStr(target), psStr(workdir), psStr(icon),
	)
	cmd := exec.Command(PowershellExe(), "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("powershell shortcut failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if _, err := os.Stat(lnk); err != nil {
		return fmt.Errorf("shortcut was not created")
	}
	return nil
}

// PowershellExe resolves the absolute Windows PowerShell binary path so CWD
// binary planting cannot hijack powershell.exe.
func PowershellExe() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	candidate := filepath.Join(root, `System32\WindowsPowerShell\v1.0\powershell.exe`)
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return "powershell.exe"
}

func psStr(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('\'')
	for _, ch := range s {
		switch ch {
		case '\'', '\u2018', '\u2019', '\u201a', '\u201b':
			b.WriteRune(ch)
		}
		b.WriteRune(ch)
	}
	b.WriteByte('\'')
	return b.String()
}
