//go:build windows

package executor

import (
	"fmt"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"github.com/ethanfly/remote-agent/proto"
)

var (
	procSendInput  = user32DLL.NewProc("SendInput")
	procVkKeyScanW = user32DLL.NewProc("VkKeyScanW")
)

const (
	inputMouse    = 0
	inputKeyboard = 1

	mouseeventfMove        = 0x0001
	mouseeventfLeftDown    = 0x0002
	mouseeventfLeftUp      = 0x0004
	mouseeventfRightDown   = 0x0008
	mouseeventfRightUp     = 0x0010
	mouseeventfMiddleDown  = 0x0020
	mouseeventfMiddleUp    = 0x0040
	mouseeventfWheel       = 0x0800
	mouseeventfVirtualDesk = 0x4000
	mouseeventfAbsolute    = 0x8000

	keyeventfExtendedKey = 0x0001
	keyeventfKeyUp       = 0x0002
	keyeventfUnicode     = 0x0004
)

type mouseInput struct {
	DX          int32
	DY          int32
	MouseData   uint32
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

type keybdInput struct {
	WVk         uint16
	WScan       uint16
	DwFlags     uint32
	Time        uint32
	DwExtraInfo uintptr
}

// inputUnion models the C INPUT union. Go has no union types, so we allocate the
// larger member (MOUSEINPUT: 32 bytes on x64, 24 on x86) and overlay KEYBDINPUT
// through a pointer cast at the same address. Allocating Mi and Ki as separate
// struct fields would double the union size and make SendInput reject cbSize.
type inputUnion struct {
	Mi mouseInput
}

// ki returns the KEYBDINPUT view overlaid on the MOUSEINPUT storage.
func (in *winInput) ki() *keybdInput {
	return (*keybdInput)(unsafe.Pointer(&in.U.Mi))
}

type winInput struct {
	Type uint32
	U    inputUnion
}

// winVK holds virtual-key code + whether it is an extended key (arrows/nav cluster).
type winVK struct {
	vk       uint16
	extended bool
}

var namedWinKeys = map[string]winVK{
	"enter": {0x0D, false}, "return": {0x0D, false},
	"esc": {0x1B, false}, "escape": {0x1B, false},
	"tab": {0x09, false}, "space": {0x20, false},
	"backspace": {0x08, false}, "back": {0x08, false},
	"delete": {0x2E, true}, "del": {0x2E, true},
	"insert": {0x2D, true}, "ins": {0x2D, true},
	"home": {0x24, true}, "end": {0x23, true},
	"pageup": {0x21, true}, "pgup": {0x21, true},
	"pagedown": {0x22, true}, "pgdn": {0x22, true},
	"up": {0x26, true}, "down": {0x28, true}, "left": {0x25, true}, "right": {0x27, true},
	"shift": {0x10, false}, "ctrl": {0x11, false}, "control": {0x11, false},
	"alt": {0x12, false}, "menu": {0x12, false},
	"win": {0x5B, true}, "super": {0x5B, true}, "meta": {0x5B, true}, "cmd": {0x5B, true},
	"capslock": {0x14, false},
}

func lookupWinKey(name string) (winVK, bool) {
	k := strings.ToLower(strings.TrimSpace(name))
	if v, ok := namedWinKeys[k]; ok {
		return v, true
	}
	if strings.HasPrefix(k, "f") && len(k) <= 3 {
		n := 0
		for _, ch := range k[1:] {
			if ch < '0' || ch > '9' {
				n = -1
				break
			}
			n = n*10 + int(ch-'0')
		}
		if n >= 1 && n <= 12 {
			return winVK{uint16(0x70 + n - 1), false}, true
		}
	}
	runes := []rune(k)
	if len(runes) == 1 {
		r := runes[0]
		v, _, _ := procVkKeyScanW.Call(uintptr(r))
		res := uint16(v & 0xFFFF)
		if res != 0xFFFF {
			vk := res & 0xFF
			extended := vk == 0x0D || vk == 0x2E
			_ = extended
			return winVK{vk, false}, true
		}
	}
	return winVK{}, false
}

func mouseFlagsForButton(button string) (down, up uint32) {
	switch button {
	case "right":
		return mouseeventfRightDown, mouseeventfRightUp
	case "middle":
		return mouseeventfMiddleDown, mouseeventfMiddleUp
	default:
		return mouseeventfLeftDown, mouseeventfLeftUp
	}
}

// SendInput divides 65536 absolute positions across the virtual desktop. Aim
// at the center of the requested pixel, not its potentially rounded left edge.
func absoluteAxis(pixel, origin, size int) int32 {
	if size < 2 {
		return 0
	}
	i := min(max(pixel-origin, 0), size-1)
	return int32((2*int64(i) + 1) * 32768 / int64(size))
}

func absMouseEvent(x, y float64) winInput {
	unlock := lockDesktopThread()
	defer unlock()
	vsLeft := systemMetric(smXVirtualScreen)
	vsTop := systemMetric(smYVirtualScreen)
	vsW := systemMetric(smCXVirtualScreen)
	vsH := systemMetric(smCYVirtualScreen)
	if vsW < 2 {
		vsW = systemMetric(smCXScreen)
	}
	if vsH < 2 {
		vsH = systemMetric(smCYScreen)
	}
	ev := winInput{Type: inputMouse}
	ev.U.Mi.DX = absoluteAxis(int(x), vsLeft, vsW)
	ev.U.Mi.DY = absoluteAxis(int(y), vsTop, vsH)
	ev.U.Mi.DwFlags = mouseeventfMove | mouseeventfAbsolute | mouseeventfVirtualDesk
	return ev
}

func mouseButtonEvent(flags uint32, data uint32) winInput {
	ev := winInput{Type: inputMouse}
	ev.U.Mi.DwFlags = flags
	ev.U.Mi.MouseData = data
	return ev
}

func wheelEvents(a proto.InputControlArgs) []winInput {
	delta := min(max(a.Delta, -50), 50)
	wheel := mouseButtonEvent(mouseeventfWheel, uint32(int32(delta*120)))
	if a.WheelAtPoint {
		return []winInput{absMouseEvent(a.X, a.Y), wheel}
	}
	return []winInput{wheel}
}

func keyVKEvent(vk uint16, extended bool, up bool) winInput {
	ev := winInput{Type: inputKeyboard}
	k := ev.ki()
	k.WVk = vk
	if extended {
		k.DwFlags |= keyeventfExtendedKey
	}
	if up {
		k.DwFlags |= keyeventfKeyUp
	}
	return ev
}

func keyUnicodeEvent(unit uint16, up bool) winInput {
	ev := winInput{Type: inputKeyboard}
	k := ev.ki()
	k.WVk = 0
	k.WScan = unit
	k.DwFlags = keyeventfUnicode
	if up {
		k.DwFlags |= keyeventfKeyUp
	}
	return ev
}

func sendInputBatch(events []winInput) error {
	if len(events) == 0 {
		return nil
	}
	cbSize := unsafe.Sizeof(winInput{})
	sent, _, callErr := procSendInput.Call(uintptr(len(events)), uintptr(unsafe.Pointer(&events[0])), cbSize)
	if int(sent) != len(events) {
		errnoCode := uintptr(0)
		if e, ok := callErr.(syscall.Errno); ok {
			errnoCode = uintptr(e)
		}
		hint := "可能被安全桌面或 UIPI 权限隔离/安全软件拦截"
		switch errnoCode {
		case 87:
			hint = "输入结构体参数无效（ERROR_INVALID_PARAMETER）"
		case 5:
			hint = "访问被拒绝：前台应用完整性级别高于被控端（UIPI）或安全桌面拦截，请以管理员身份运行被控端后重试"
		}
		return &ToolError{Code: "exec_error", Message: fmt.Sprintf("SendInput 仅成功发送 %d/%d 个输入事件（Win32 错误码 %d：%s）", sent, len(events), errnoCode, hint)}
	}
	return nil
}

func sendPlatformInput(a proto.InputControlArgs) (string, error) {
	if err := checkInteractiveDesktop(); err != nil {
		return "", err
	}
	switch a.Action {
	case "move":
		return "moved", sendInputBatch([]winInput{absMouseEvent(a.X, a.Y)})
	case "click":
		down, up := mouseFlagsForButton(a.Button)
		evs := []winInput{
			absMouseEvent(a.X, a.Y),
			mouseButtonEvent(down, 0),
			mouseButtonEvent(up, 0),
		}
		return "clicked", sendInputBatch(evs)
	case "down":
		down, _ := mouseFlagsForButton(a.Button)
		return "button down", sendInputBatch([]winInput{mouseButtonEvent(down, 0)})
	case "up":
		_, up := mouseFlagsForButton(a.Button)
		return "button up", sendInputBatch([]winInput{mouseButtonEvent(up, 0)})
	case "wheel":
		return "wheeled", sendInputBatch(wheelEvents(a))
	case "key":
		wk, ok := lookupWinKey(a.Key)
		if !ok {
			return "", &ToolError{Code: "invalid_args", Message: "unknown key: " + a.Key}
		}
		// Shifted single character like "A" or "!" via VkKeyScan shift state:
		runes := []rune(strings.TrimSpace(a.Key))
		var evs []winInput
		if len(runes) == 1 {
			v, _, _ := procVkKeyScanW.Call(uintptr(runes[0]))
			shiftState := uint16(v>>8) & 0xFF
			if shiftState&1 != 0 {
				evs = append(evs, keyVKEvent(0x10, false, false))
				defer sendInputBatch([]winInput{keyVKEvent(0x10, false, true)})
			}
		}
		evs = append(evs, keyVKEvent(wk.vk, wk.extended, false), keyVKEvent(wk.vk, wk.extended, true))
		return "key sent", sendInputBatch(evs)
	case "type":
		units := utf16.Encode([]rune(a.Text))
		const batchUnits = 32
		for i := 0; i < len(units); i += batchUnits {
			end := i + batchUnits
			if end > len(units) {
				end = len(units)
			}
			evs := make([]winInput, 0, (end-i)*2)
			for _, u := range units[i:end] {
				evs = append(evs, keyUnicodeEvent(u, false), keyUnicodeEvent(u, true))
			}
			if err := sendInputBatch(evs); err != nil {
				return "", err
			}
		}
		return fmt.Sprintf("typed %d chars", len(units)/2), nil
	case "hotkey":
		var mods []winVK
		var mainWin winVK
		hasMain := false
		for _, kn := range a.Keys {
			wk, ok := lookupWinKey(kn)
			if !ok {
				return "", &ToolError{Code: "invalid_args", Message: "unknown key in hotkey: " + kn}
			}
			low := strings.ToLower(strings.TrimSpace(kn))
			isMod := low == "ctrl" || low == "control" || low == "alt" || low == "shift" || low == "win" || low == "super" || low == "meta" || low == "cmd"
			if isMod {
				mods = append(mods, wk)
			} else {
				if hasMain {
					return "", &ToolError{Code: "invalid_args", Message: "hotkey supports multiple modifiers plus one main key"}
				}
				mainWin = wk
				hasMain = true
			}
		}
		var evs []winInput
		for _, m := range mods {
			evs = append(evs, keyVKEvent(m.vk, m.extended, false))
		}
		if hasMain {
			evs = append(evs, keyVKEvent(mainWin.vk, mainWin.extended, false), keyVKEvent(mainWin.vk, mainWin.extended, true))
		}
		for i := len(mods) - 1; i >= 0; i-- {
			evs = append(evs, keyVKEvent(mods[i].vk, mods[i].extended, true))
		}
		return "hotkey sent", sendInputBatch(evs)
	}
	return "", &ToolError{Code: "invalid_args", Message: "unsupported action"}
}
