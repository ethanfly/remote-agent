//go:build windows

// Package tray implements a lightweight zero-CGO Win32 system tray icon with
// status tooltip, emergency pause toggle, pending approval notifications, and
// native MessageBoxW local confirmation prompts.
package tray

import (
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/ethanfly/remote-agent/proto"
)

const (
	wmApp         = 0x8000
	wmTray        = wmApp + 1
	wmShowApprove = wmApp + 2
	wmUpdateTip   = wmApp + 3
	wmQuitApp     = wmApp + 4
	wmNotify      = wmApp + 5

	wmDestroy    = 0x0002
	wmCommand    = 0x0111
	wmRButtonUp  = 0x0205
	wmLButtonDbl = 0x0203

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifWarning = 0x00000002

	mfString       = 0x00000000
	mfSeparator    = 0x00000800
	mfGrayed       = 0x00000001
	tpmRightBtn    = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	mbYesNo       = 0x00000004
	mbIconWarning = 0x00000030
	mbTopMost     = 0x00040000
	idYes         = 6

	cmdStatus      = 1001
	cmdTogglePause = 1002
	cmdReview      = 1003
	cmdQuit        = 1004
	cmdStopInput   = 1005

	idiApplication = 32512
	imageIcon      = 1
	lrDefaultColor = 0x00000000
	smCxIcon       = 11
	smCyIcon       = 12
	smCxSmIcon     = 49
	smCySmIcon     = 50
	appIconResID   = 1
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW = user32.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32.NewProc("CreateWindowExW")
	procDefWindowProcW   = user32.NewProc("DefWindowProcW")
	procDestroyWindow    = user32.NewProc("DestroyWindow")
	procGetMessageW      = user32.NewProc("GetMessageW")
	procTranslateMessage = user32.NewProc("TranslateMessage")
	procDispatchMessageW = user32.NewProc("DispatchMessageW")
	procPostMessageW     = user32.NewProc("PostMessageW")
	procPostQuitMessage  = user32.NewProc("PostQuitMessage")
	procLoadIconW        = user32.NewProc("LoadIconW")
	procLoadImageW       = user32.NewProc("LoadImageW")
	procDestroyIcon      = user32.NewProc("DestroyIcon")
	procGetSystemMetrics = user32.NewProc("GetSystemMetrics")
	procCreatePopupMenu  = user32.NewProc("CreatePopupMenu")
	procAppendMenuW      = user32.NewProc("AppendMenuW")
	procTrackPopupMenu   = user32.NewProc("TrackPopupMenu")
	procDestroyMenu      = user32.NewProc("DestroyMenu")
	procGetCursorPos     = user32.NewProc("GetCursorPos")
	procSetForegroundWin = user32.NewProc("SetForegroundWindow")
	procMessageBoxW      = user32.NewProc("MessageBoxW")
	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     windows.Handle
	HIcon         windows.Handle
	HCursor       windows.Handle
	HbrBackground windows.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       windows.Handle
}

type point struct {
	X, Y int32
}

type msg struct {
	HWnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             windows.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            windows.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         windows.GUID
	HBalloonIcon     windows.Handle
}

type Callbacks struct {
	OnTogglePause func()
	IsPaused      func() bool
	OnDecision    func(approvalID, callID string, approved bool)
	OnQuit        func()
	OnStopInput   func()
}

type Tray struct {
	cb          Callbacks
	mu          sync.Mutex
	hwnd        windows.Handle
	nid         notifyIconDataW
	status      string
	paused      bool
	inputActive bool
	pending     []proto.ApprovalNotifyPayload
	notice      balloonNotice
}

type balloonNotice struct {
	title   string
	body    string
	warning bool
}

var (
	activeTrayMu sync.Mutex
	activeTray   *Tray
)

func New(cb Callbacks) *Tray {
	return &Tray{cb: cb, status: "connecting"}
}

func (t *Tray) SetStatus(status string, paused bool) {
	t.mu.Lock()
	t.status = status
	t.paused = paused
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmUpdateTip, 0, 0)
	}
}

func (t *Tray) SetInputControlActive(active bool) {
	t.mu.Lock()
	t.inputActive = active
	t.mu.Unlock()
}

func (t *Tray) NotifyApproval(a proto.ApprovalNotifyPayload) {
	t.mu.Lock()
	t.pending = append(t.pending, a)
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmShowApprove, 0, 0)
	}
}

func (t *Tray) ResolveApproval(approvalID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	filtered := t.pending[:0]
	for _, a := range t.pending {
		if a.ApprovalID != approvalID {
			filtered = append(filtered, a)
		}
	}
	t.pending = filtered
}

// Notify shows a transient tray balloon (informational or warning) from any
// goroutine; the balloon itself is displayed on the tray window thread.
func (t *Tray) Notify(title, body string, warning bool) {
	t.mu.Lock()
	t.notice = balloonNotice{title: title, body: body, warning: warning}
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmNotify, 0, 0)
	}
}

func (t *Tray) PromptSync(title, body string) bool {
	tPtr, _ := windows.UTF16PtrFromString(title)
	bPtr, _ := windows.UTF16PtrFromString(body)
	ret, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(bPtr)), uintptr(unsafe.Pointer(tPtr)), mbYesNo|mbIconWarning|mbTopMost)
	return ret == idYes
}

func (t *Tray) Stop() {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmQuitApp, 0, 0)
	}
}

func (t *Tray) Run() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	activeTrayMu.Lock()
	activeTray = t
	activeTrayMu.Unlock()
	defer func() {
		activeTrayMu.Lock()
		if activeTray == t {
			activeTray = nil
		}
		activeTrayMu.Unlock()
	}()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString("RemoteAgentTrayClass")

	cxLg, _, _ := procGetSystemMetrics.Call(smCxIcon)
	cyLg, _, _ := procGetSystemMetrics.Call(smCyIcon)
	cxSm, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	cySm, _, _ := procGetSystemMetrics.Call(smCySmIcon)

	hIconLg, _, _ := procLoadImageW.Call(hInst, uintptr(appIconResID), imageIcon, cxLg, cyLg, lrDefaultColor)
	hIconSm, _, _ := procLoadImageW.Call(hInst, uintptr(appIconResID), imageIcon, cxSm, cySm, lrDefaultColor)
	ownsLg := hIconLg != 0
	ownsSm := hIconSm != 0
	if hIconLg == 0 {
		hIconLg, _, _ = procLoadIconW.Call(0, uintptr(idiApplication))
	}
	if hIconSm == 0 {
		hIconSm = hIconLg
	}
	defer func() {
		if ownsLg {
			_, _, _ = procDestroyIcon.Call(hIconLg)
		}
		if ownsSm && hIconSm != hIconLg {
			_, _, _ = procDestroyIcon.Call(hIconSm)
		}
	}()

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     windows.Handle(hInst),
		HIcon:         windows.Handle(hIconLg),
		HIconSm:       windows.Handle(hIconSm),
		LpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	winName, _ := windows.UTF16PtrFromString("RemoteAgentTray")
	hwnd, _, err := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(winName)), 0, 0, 0, 0, 0, 0, 0, hInst, 0)
	if hwnd == 0 {
		return err
	}

	t.mu.Lock()
	t.hwnd = windows.Handle(hwnd)
	t.nid = notifyIconDataW{
		CbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		HWnd:             windows.Handle(hwnd),
		UID:              1,
		UFlags:           nifMessage | nifIcon | nifTip,
		UCallbackMessage: wmTray,
		HIcon:            windows.Handle(hIconSm),
		HBalloonIcon:     windows.Handle(hIconLg),
	}
	copyUTF16(t.nid.SzTip[:], t.tipTextLocked())
	nid := t.nid
	t.mu.Unlock()

	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	defer func() {
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	}()

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	return nil
}

func (t *Tray) tipTextLocked() string {
	state := t.status
	if t.paused {
		state = "PAUSED (Emergency Stop)"
	}
	return fmt.Sprintf("Remote Agent - %s", state)
}

func (t *Tray) updateTip() {
	t.mu.Lock()
	t.nid.UFlags = nifTip
	copyUTF16(t.nid.SzTip[:], t.tipTextLocked())
	nid := t.nid
	t.mu.Unlock()
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) showBalloon(title, body string, warning bool) {
	t.mu.Lock()
	nid := t.nid
	nid.UFlags = nifInfo
	copyUTF16(nid.SzInfoTitle[:], title)
	copyUTF16(nid.SzInfo[:], body)
	nid.DwInfoFlags = niifInfo
	if warning {
		nid.DwInfoFlags = niifWarning
	}
	t.mu.Unlock()
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *Tray) reviewNextPending() {
	t.mu.Lock()
	if len(t.pending) == 0 {
		t.mu.Unlock()
		return
	}
	a := t.pending[0]
	t.pending = t.pending[1:]
	t.mu.Unlock()

	body := fmt.Sprintf("Device: %s\nRequested by: %s\nTool: %s\nRisk: %s\nReason: %s\n\nArgs:\n%s\n\nApprove this action?",
		a.DeviceName, a.RequestedBy, a.Tool, a.RiskLevel, a.Reason, string(a.Args))
	approved := t.PromptSync("Remote Agent - Approval Required", body)
	if t.cb.OnDecision != nil {
		go t.cb.OnDecision(a.ApprovalID, a.CallID, approved)
	}
}

func (t *Tray) showContextMenu(hwnd windows.Handle) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(hMenu) }()

	t.mu.Lock()
	statusLine := fmt.Sprintf("Status: %s", t.status)
	paused := t.paused
	inputActive := t.inputActive
	pendingCount := len(t.pending)
	t.mu.Unlock()

	appendMenuStr(hMenu, mfString|mfGrayed, cmdStatus, statusLine)
	if inputActive {
		appendMenuStr(hMenu, mfString, cmdStopInput, "Stop Remote Input Control (停止远程键鼠控制)")
	}
	if pendingCount > 0 {
		appendMenuStr(hMenu, mfString, cmdReview, fmt.Sprintf("Review Pending Approval (%d)", pendingCount))
	}
	pauseLabel := "Pause / Emergency Stop"
	if paused {
		pauseLabel = "Resume Remote Execution"
	}
	appendMenuStr(hMenu, mfString, cmdTogglePause, pauseLabel)
	_, _, _ = procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
	appendMenuStr(hMenu, mfString, cmdQuit, "Quit Remote Agent")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(uintptr(hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(hMenu, tpmRightBtn|tpmBottomAlign|tpmReturnCmd, uintptr(pt.X), uintptr(pt.Y), 0, uintptr(hwnd), 0)
	switch cmd {
	case cmdTogglePause:
		if t.cb.OnTogglePause != nil {
			go t.cb.OnTogglePause()
		}
	case cmdReview:
		go t.reviewNextPending()
	case cmdStopInput:
		if t.cb.OnStopInput != nil {
			go t.cb.OnStopInput()
		}
	case cmdQuit:
		if t.cb.OnQuit != nil {
			go t.cb.OnQuit()
		}
		_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
	}
}

func appendMenuStr(hMenu uintptr, flags uintptr, id uintptr, text string) {
	ptr, _ := windows.UTF16PtrFromString(text)
	_, _, _ = procAppendMenuW.Call(hMenu, flags, id, uintptr(unsafe.Pointer(ptr)))
}

func copyUTF16(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(u) > len(dst) {
		copy(dst, u[:len(dst)-1])
		dst[len(dst)-1] = 0
		return
	}
	copy(dst, u)
}

func wndProc(hwnd windows.Handle, uMsg uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.Lock()
	t := activeTray
	activeTrayMu.Unlock()

	switch uMsg {
	case wmTray:
		if t != nil {
			if lParam == wmRButtonUp {
				t.showContextMenu(hwnd)
			} else if lParam == wmLButtonDbl {
				go t.reviewNextPending()
			}
		}
		return 0
	case wmUpdateTip:
		if t != nil {
			t.updateTip()
		}
		return 0
	case wmNotify:
		if t != nil {
			t.mu.Lock()
			n := t.notice
			t.mu.Unlock()
			if n.title != "" {
				t.showBalloon(n.title, n.body, n.warning)
			}
		}
		return 0
	case wmShowApprove:
		if t != nil {
			t.mu.Lock()
			var latest *proto.ApprovalNotifyPayload
			if len(t.pending) > 0 {
				cp := t.pending[len(t.pending)-1]
				latest = &cp
			}
			t.mu.Unlock()
			if latest != nil {
				t.showBalloon(
					"Remote Agent: Approval Needed",
					fmt.Sprintf("[%s] %s — double-click tray icon to decide", latest.RiskLevel, latest.Tool),
					latest.RiskLevel == proto.RiskHigh || latest.RiskLevel == proto.RiskCritical,
				)
			}
		}
		return 0
	case wmQuitApp:
		_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(uMsg), wParam, lParam)
	return ret
}
