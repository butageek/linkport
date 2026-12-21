//go:build windows

package tray

import (
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/butageek/linkport/internal/paths"
	"github.com/butageek/linkport/internal/portal"
	"github.com/butageek/linkport/internal/update"
	"github.com/butageek/linkport/internal/version"
	"github.com/butageek/linkport/internal/win"
	"github.com/butageek/linkport/resources"
	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procRegisterWindowMessageW   = user32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procTrackPopupMenuEx         = user32.NewProc("TrackPopupMenuEx")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procOpenClipboard            = user32.NewProc("OpenClipboard")
	procEmptyClipboard           = user32.NewProc("EmptyClipboard")
	procSetClipboardData         = user32.NewProc("SetClipboardData")
	procCloseClipboard           = user32.NewProc("CloseClipboard")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")

	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	procGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	procGlobalLock       = kernel32.NewProc("GlobalLock")
	procGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	procGlobalFree       = kernel32.NewProc("GlobalFree")
	procRtlMoveMemory    = kernel32.NewProc("RtlMoveMemory")
)

const (
	wmNull         = 0x0000
	wmDestroy      = 0x0002
	wmLButtonUp    = 0x0202
	wmRButtonUp    = 0x0205
	wmApp          = 0x8000
	wmTrayCallback = wmApp + 1
	wmTraySync     = wmApp + 2
	wmTrayStop     = wmApp + 3

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfChecked   = 0x00000008

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	gmemMoveable  = 0x0002
	cfUnicodeText = 13

	cmdOpen      = 1001
	cmdCopy      = 1002
	cmdAutoStart = 1003
	cmdPause     = 1004
	cmdUpdate    = 1005
	cmdRestart   = 1006
	cmdQuit      = 1007
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type point struct {
	x, y int32
}

type winMsg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hwnd             windows.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

var (
	restartRequested atomic.Bool
	activeInstance   atomic.Pointer[trayInstance]
)

// RestartRequested reports whether shutdown was requested by tray "Restart Linkport".
func RestartRequested() bool {
	return restartRequested.Load()
}

// Handle controls a running Windows system tray icon thread.
type Handle struct {
	inst *trayInstance
	done chan struct{}
}

type trayInstance struct {
	state            *portal.ServerState
	hwnd             atomic.Uintptr
	iconActive       windows.Handle
	iconPaused       windows.Handle
	taskbarCreatedId uint32
	added            bool
}

// Spawn starts the Win32 tray icon on its own OS-locked message loop thread
// and wires portal update hooks to refresh the tray tooltip/icon.
func Spawn(state *portal.ServerState) *Handle {
	ready := make(chan struct{})
	done := make(chan struct{})
	inst := &trayInstance{state: state}

	state.Hooks = portal.Hooks{
		OnUpdateChecked:       func() { inst.post(wmTraySync) },
		OnUpdateInstalling:    func() { inst.post(wmTraySync) },
		OnUpdateInstallFailed: func() { inst.post(wmTraySync) },
	}

	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		if err := inst.run(ready); err != nil {
			fmt.Fprintf(os.Stderr, "linkport: tray unavailable: %v\n", err)
		}
	}()

	<-ready
	return &Handle{inst: inst, done: done}
}

// Stop removes the tray icon and waits for the Win32 message thread to exit.
func (h *Handle) Stop() {
	if h == nil {
		return
	}
	h.inst.post(wmTrayStop)
	<-h.done
}

func (t *trayInstance) post(msg uint32) {
	if hwnd := t.hwnd.Load(); hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, uintptr(msg), 0, 0)
	}
}

func (t *trayInstance) run(ready chan struct{}) error {
	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString("LinkportTrayWindow")
	tbName, _ := windows.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tbName)))
	t.taskbarCreatedId = uint32(tbMsg)

	activeInstance.Store(t)
	defer activeInstance.Store(nil)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(trayWndProc),
		hInstance:     windows.Handle(hInst),
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0, 0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		close(ready)
		return fmt.Errorf("CreateWindowExW: %w", err)
	}
	t.hwnd.Store(hwnd)
	defer t.hwnd.Store(0)

	t.iconActive = iconFromPNG(resources.TrayIconPNG(false))
	t.iconPaused = iconFromPNG(resources.TrayIconPNG(true))
	defer func() {
		if t.iconActive != 0 {
			_, _, _ = procDestroyIcon.Call(uintptr(t.iconActive))
		}
		if t.iconPaused != 0 {
			_, _, _ = procDestroyIcon.Call(uintptr(t.iconPaused))
		}
	}()

	t.addIcon()
	close(ready)

	var m winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	t.removeIcon()
	return nil
}

func trayWndProc(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	t := activeInstance.Load()
	if t != nil {
		if t.taskbarCreatedId != 0 && msg == t.taskbarCreatedId {
			t.added = false
			t.addIcon()
			return 0
		}
		switch msg {
		case wmTrayCallback:
			switch uint32(lParam) {
			case wmLButtonUp:
				go portal.OpenPortalURL(t.state.Port, t.state.Token)
			case wmRButtonUp:
				t.showContextMenu()
			}
			return 0
		case wmTraySync:
			t.modifyIcon()
			return 0
		case wmTrayStop:
			t.removeIcon()
			_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
			return 0
		case wmDestroy:
			t.hwnd.Store(0)
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}
	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return ret
}

func (t *trayInstance) currentIcon() windows.Handle {
	if paths.IsPaused() && t.iconPaused != 0 {
		return t.iconPaused
	}
	return t.iconActive
}

func (t *trayInstance) currentTooltip() string {
	if update.IsInstalling() {
		return fmt.Sprintf("Linkport %s — installing update…", version.Version)
	}
	if paths.IsPaused() {
		return fmt.Sprintf("Linkport %s — routing paused (all links to default browser)", version.Version)
	}
	return fmt.Sprintf("Linkport %s — rule-based browser router", version.Version)
}

func (t *trayInstance) makeNID() notifyIconDataW {
	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hwnd:             windows.Handle(t.hwnd.Load()),
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayCallback,
		hIcon:            t.currentIcon(),
	}
	copyUTF16(nid.szTip[:], t.currentTooltip())
	return nid
}

func (t *trayInstance) addIcon() {
	if t.added || t.hwnd.Load() == 0 {
		return
	}
	nid := t.makeNID()
	if r, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid))); r != 0 {
		t.added = true
	}
}

func (t *trayInstance) modifyIcon() {
	if !t.added || t.hwnd.Load() == 0 {
		return
	}
	nid := t.makeNID()
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *trayInstance) removeIcon() {
	if !t.added || t.hwnd.Load() == 0 {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hwnd:   windows.Handle(t.hwnd.Load()),
		uID:    1,
	}
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	t.added = false
}

func (t *trayInstance) showContextMenu() {
	hmenu, _, _ := procCreatePopupMenu.Call()
	if hmenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hmenu)

	appendItem := func(flags uint32, id uintptr, label string) {
		var p *uint16
		if label != "" {
			p, _ = windows.UTF16PtrFromString(label)
		}
		_, _, _ = procAppendMenuW.Call(hmenu, uintptr(flags), id, uintptr(unsafe.Pointer(p)))
	}

	autoFlags := uint32(mfString)
	if win.IsAutoStartEnabled() {
		autoFlags |= mfChecked
	}
	pauseFlags := uint32(mfString)
	if paths.IsPaused() {
		pauseFlags |= mfChecked
	}

	checked := t.state.Svc.SnapshotUpdate()
	updAction := update.TrayActionText(checked)
	updStatus := update.TrayStatusText(checked)
	updFlags := uint32(mfString)
	if update.IsInstalling() {
		updAction, updStatus = update.TrayInstallingText(checked)
		updFlags |= mfGrayed | mfDisabled
	}

	appendItem(mfString, cmdOpen, "Open Linkport portal")
	appendItem(mfString, cmdCopy, "Copy portal URL")
	appendItem(mfSeparator, 0, "")
	appendItem(autoFlags, cmdAutoStart, "Start Linkport when I sign in")
	appendItem(pauseFlags, cmdPause, "Pause routing (all links to default browser)")
	appendItem(updFlags, cmdUpdate, updAction)
	appendItem(mfString|mfGrayed|mfDisabled, 0, updStatus)
	appendItem(mfSeparator, 0, "")
	appendItem(mfString|mfGrayed|mfDisabled, 0, fmt.Sprintf("Version %s", version.Version))
	appendItem(mfString|mfGrayed|mfDisabled, 0, fmt.Sprintf("Portal: http://127.0.0.1:%d", t.state.Port))
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdRestart, "Restart Linkport")
	appendItem(mfString, cmdQuit, "Quit Linkport")

	var pt point
	hwnd := t.hwnd.Load()
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	cmd, _, _ := procTrackPopupMenuEx.Call(
		hmenu,
		tpmRightButton|tpmReturnCmd|tpmNoNotify,
		uintptr(pt.x),
		uintptr(pt.y),
		hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(hwnd, wmNull, 0, 0)

	switch cmd {
	case cmdOpen:
		go portal.OpenPortalURL(t.state.Port, t.state.Token)
	case cmdCopy:
		setClipboardText(t.hwnd.Load(), t.state.PortalURL())
	case cmdAutoStart:
		if _, err := t.state.Svc.ToggleAutoStart(); err != nil {
			fmt.Fprintf(os.Stderr, "linkport: auto-start toggle failed: %v\n", err)
		}
	case cmdPause:
		if _, err := t.state.Svc.TogglePause(); err != nil {
			fmt.Fprintf(os.Stderr, "linkport: pause toggle failed: %v\n", err)
		}
		t.modifyIcon()
	case cmdUpdate:
		if cur := t.state.Svc.SnapshotUpdate(); cur != nil && cur.Available {
			if err := t.state.Svc.InstallUpdate(
				t.state.Hooks.OnUpdateInstalling,
				t.state.Hooks.OnUpdateInstallFailed,
			); err != nil {
				fmt.Fprintf(os.Stderr, "linkport: %v\n", err)
			}
		} else {
			go t.state.CheckUpdateAndNotify()
		}
	case cmdRestart:
		restartRequested.Store(true)
		t.state.RequestQuit()
		t.post(wmTrayStop)
	case cmdQuit:
		t.state.RequestQuit()
		t.post(wmTrayStop)
	}
}

func iconFromPNG(data []byte) windows.Handle {
	if len(data) == 0 {
		return 0
	}
	h, _, _ := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		1,          // fIcon = TRUE
		0x00030000, // dwVer
		32,
		32,
		0,
	)
	return windows.Handle(h)
}

func copyUTF16(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	u := utf16.Encode([]rune(s))
	n := len(u)
	if n >= len(dst) {
		n = len(dst) - 1
	}
	copy(dst[:n], u[:n])
	dst[n] = 0
}

func setClipboardText(hwnd uintptr, text string) bool {
	r, _, _ := procOpenClipboard.Call(hwnd)
	if r == 0 {
		return false
	}
	defer procCloseClipboard.Call()

	u := utf16.Encode([]rune(text))
	u = append(u, 0)
	bytesLen := uintptr(len(u) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, bytesLen)
	if hMem == 0 {
		return false
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u[0])), bytesLen)
	_, _, _ = procGlobalUnlock.Call(hMem)

	if ok, _, _ := procEmptyClipboard.Call(); ok == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	if ok, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem); ok == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	return true
}
