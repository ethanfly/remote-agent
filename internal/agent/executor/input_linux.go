//go:build linux

package executor

import (
	"fmt"
	"strings"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"github.com/jezek/xgb/xtest"

	"github.com/ethanfly/remote-agent/proto"
)

// Standard X11 keysym constants (stable per X11 protocol specification).
const (
	xkBackSpace = 0xFF08
	xkTab       = 0xFF09
	xkReturn    = 0xFF0D
	xkEscape    = 0xFF1B
	xkHome      = 0xFF50
	xkLeft      = 0xFF51
	xkUp        = 0xFF52
	xkRight     = 0xFF53
	xkDown      = 0xFF54
	xkPageUp    = 0xFF55
	xkPageDown  = 0xFF56
	xkEnd       = 0xFF57
	xkInsert    = 0xFF63
	xkDelete    = 0xFFFF
	xkF1        = 0xFFBE
	xkShiftL    = 0xFFE1
	xkControlL  = 0xFFE3
	xkAltL      = 0xFFE9
	xkSuperL    = 0xFFEB
)

var namedLinuxKeysyms = map[string]xproto.Keysym{
	"enter": xkReturn, "return": xkReturn,
	"esc": xkEscape, "escape": xkEscape,
	"tab": xkTab, "space": 0x20,
	"backspace": xkBackSpace, "back": xkBackSpace,
	"delete": xkDelete, "del": xkDelete,
	"insert": xkInsert, "ins": xkInsert,
	"home": xkHome, "end": xkEnd,
	"pageup": xkPageUp, "pgup": xkPageUp,
	"pagedown": xkPageDown, "pgdn": xkPageDown,
	"up": xkUp, "down": xkDown, "left": xkLeft, "right": xkRight,
	"shift": xkShiftL, "ctrl": xkControlL, "control": xkControlL,
	"alt": xkAltL, "win": xkSuperL, "super": xkSuperL, "meta": xkSuperL, "cmd": xkSuperL,
}

type xKeyMap struct {
	perKeycode int
	minKC      int
	maxKC      int
	byKeycode  map[int][]xproto.Keysym
	byKeysym   map[xproto.Keysym]int
}

func buildXKeyMap(c *xgb.Conn) (*xKeyMap, error) {
	setup := xproto.Setup(c)
	minKC, maxKC := int(setup.MinKeycode), int(setup.MaxKeycode)
	count := maxKC - minKC + 1
	if count > 255 {
		count = 255
		maxKC = minKC + count - 1
	}
	rep, err := xproto.GetKeyboardMapping(c, xproto.Keycode(minKC), byte(count)).Reply()
	if err != nil {
		return nil, err
	}
	perKC := int(rep.KeysymsPerKeycode)
	if perKC <= 0 {
		perKC = 4
	}
	km := &xKeyMap{
		perKeycode: perKC,
		minKC:      minKC,
		maxKC:      maxKC,
		byKeycode:  make(map[int][]xproto.Keysym, count),
		byKeysym:   make(map[xproto.Keysym]int, count),
	}
	for i := 0; i < count; i++ {
		kc := minKC + i
		start := i * perKC
		if start+perKC > len(rep.Keysyms) {
			break
		}
		syms := append([]xproto.Keysym(nil), rep.Keysyms[start:start+perKC]...)
		km.byKeycode[kc] = syms
		for col, ks := range syms {
			if ks == 0 {
				continue
			}
			if _, exists := km.byKeysym[ks]; !exists || col == 0 {
				if cur, ok := km.byKeysym[ks]; !ok || km.byKeycode[cur][0] != ks {
					km.byKeysym[ks] = kc
				}
			}
		}
	}
	return km, nil
}

// resolve returns keycode and whether Shift must be held for this keysym.
func (km *xKeyMap) resolve(ks xproto.Keysym) (int, bool, bool) {
	kc, ok := km.byKeysym[ks]
	if !ok {
		return 0, false, false
	}
	syms := km.byKeycode[kc]
	shift := len(syms) > 0 && syms[0] != ks && syms[0] != 0
	return kc, shift, true
}

// ensureKeysym maps keysym to a keycode, temporarily remapping an unused keycode
// via XChangeKeyboardMapping when needed (e.g. CJK characters with Unicode keysyms).
func (km *xKeyMap) ensureKeysym(c *xgb.Conn, ks xproto.Keysym) (kc int, shift bool, restore func(), err error) {
	if kc, shift, ok := km.resolve(ks); ok {
		return kc, shift, nil, nil
	}
	for cand := km.maxKC; cand >= km.minKC; cand-- {
		syms, exists := km.byKeycode[cand]
		if !exists {
			continue
		}
		used := false
		for _, s := range syms {
			if s != 0 {
				used = true
				break
			}
		}
		if used {
			continue
		}
		orig := append([]xproto.Keysym(nil), syms...)
		newSyms := make([]xproto.Keysym, km.perKeycode)
		newSyms[0] = ks
		if len(newSyms) > 1 {
			newSyms[1] = ks
		}
		xproto.ChangeKeyboardMapping(c, 1, xproto.Keycode(cand), byte(km.perKeycode), newSyms)
		km.byKeycode[cand] = newSyms
		km.byKeysym[ks] = cand
		return cand, false, func() {
			xproto.ChangeKeyboardMapping(c, 1, xproto.Keycode(cand), byte(len(orig)), orig)
			km.byKeycode[cand] = orig
			delete(km.byKeysym, ks)
		}, nil
	}
	return 0, false, nil, fmt.Errorf("no free keycode to map Unicode keysym 0x%x", uint32(ks))
}

func keysymForRune(r rune) xproto.Keysym {
	switch r {
	case '\n', '\r':
		return xkReturn
	case '\t':
		return xkTab
	}
	if r >= 0x20 && r <= 0x7E {
		return xproto.Keysym(r)
	}
	if r >= 0xA0 && r <= 0xFF {
		return xproto.Keysym(r)
	}
	return xproto.Keysym(0x01000000 + uint32(r))
}

func lookupLinuxKeysym(name string) (xproto.Keysym, bool) {
	k := strings.ToLower(strings.TrimSpace(name))
	if ks, ok := namedLinuxKeysyms[k]; ok {
		return ks, true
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
			return xkF1 + xproto.Keysym(n-1), true
		}
	}
	runes := []rune(k)
	if len(runes) == 1 {
		return keysymForRune(runes[0]), true
	}
	// Also accept single-character original case (e.g. "A")
	origRunes := []rune(strings.TrimSpace(name))
	if len(origRunes) == 1 {
		return keysymForRune(origRunes[0]), true
	}
	return 0, false
}

func xKeyEvent(c *xgb.Conn, kc int, press bool) {
	typ := byte(xproto.KeyPress)
	if !press {
		typ = byte(xproto.KeyRelease)
	}
	xtest.FakeInput(c, typ, byte(kc), 0, 0, 0, 0, 0)
}

func xButtonEvent(c *xgb.Conn, btn byte, press bool) {
	typ := byte(xproto.ButtonPress)
	if !press {
		typ = byte(xproto.ButtonRelease)
	}
	xtest.FakeInput(c, typ, btn, 0, 0, 0, 0, 0)
}

func xRoundTrip(c *xgb.Conn) error {
	_, err := xproto.GetInputFocus(c).Reply()
	return err
}

func sendPlatformInput(a proto.InputControlArgs) (string, error) {
	xMu.Lock()
	defer xMu.Unlock()

	c, err := getXConn()
	if err != nil {
		return "", err
	}
	root := xproto.Setup(c).DefaultScreen(c).Root

	fail := func(msg string) (string, error) {
		resetXConn()
		return "", &ToolError{Code: "exec_error", Message: msg}
	}

	switch a.Action {
	case "move":
		if err := xtest.Init(c); err != nil {
			return fail("XTEST extension unavailable: " + err.Error())
		}
		xproto.WarpPointer(c, 0, root, 0, 0, 0, 0, int16(a.X), int16(a.Y))
		if err := xRoundTrip(c); err != nil {
			return fail("X11 WarpPointer failed: " + err.Error())
		}
		return "moved", nil
	case "click", "down", "up":
		if err := xtest.Init(c); err != nil {
			return fail("XTEST extension unavailable: " + err.Error())
		}
		btn := byte(1)
		switch a.Button {
		case "right":
			btn = 3
		case "middle":
			btn = 2
		}
		if a.Action != "up" {
			xproto.WarpPointer(c, 0, root, 0, 0, 0, 0, int16(a.X), int16(a.Y))
		}
		switch a.Action {
		case "click":
			xButtonEvent(c, btn, true)
			xButtonEvent(c, btn, false)
		case "down":
			xButtonEvent(c, btn, true)
		case "up":
			xButtonEvent(c, btn, false)
		}
		if err := xRoundTrip(c); err != nil {
			return fail("X11 button event failed: " + err.Error())
		}
		return a.Action + " sent", nil
	case "wheel":
		if err := xtest.Init(c); err != nil {
			return fail("XTEST extension unavailable: " + err.Error())
		}
		if a.WheelAtPoint {
			xproto.WarpPointer(c, 0, root, 0, 0, 0, 0, int16(a.X), int16(a.Y))
		}
		delta := a.Delta
		if delta > 20 {
			delta = 20
		}
		if delta < -20 {
			delta = -20
		}
		btn := byte(5)
		if delta > 0 {
			btn = 4
		}
		n := delta
		if n < 0 {
			n = -n
		}
		for i := 0; i < n; i++ {
			xButtonEvent(c, btn, true)
			xButtonEvent(c, btn, false)
		}
		if err := xRoundTrip(c); err != nil {
			return fail("X11 wheel event failed: " + err.Error())
		}
		return "wheeled", nil
	case "key":
		if err := xtest.Init(c); err != nil {
			return fail("XTEST extension unavailable: " + err.Error())
		}
		ks, ok := lookupLinuxKeysym(a.Key)
		if !ok {
			return "", &ToolError{Code: "invalid_args", Message: "unknown key: " + a.Key}
		}
		km, kerr := buildXKeyMap(c)
		if kerr != nil {
			return fail("GetKeyboardMapping failed: " + kerr.Error())
		}
		kc, shift, restore, kerr := km.ensureKeysym(c, ks)
		if kerr != nil {
			return "", &ToolError{Code: "invalid_args", Message: kerr.Error()}
		}
		if restore != nil {
			defer restore()
		}
		shiftKC := 0
		if shift {
			shiftKC, _, _ = km.resolve(xkShiftL)
		}
		if shiftKC != 0 {
			xKeyEvent(c, shiftKC, true)
		}
		xKeyEvent(c, kc, true)
		xKeyEvent(c, kc, false)
		if shiftKC != 0 {
			xKeyEvent(c, shiftKC, false)
		}
		if err := xRoundTrip(c); err != nil {
			return fail("X11 key event failed: " + err.Error())
		}
		return "key sent", nil
	case "type":
		if err := xtest.Init(c); err != nil {
			return fail("XTEST extension unavailable: " + err.Error())
		}
		km, kerr := buildXKeyMap(c)
		if kerr != nil {
			return fail("GetKeyboardMapping failed: " + kerr.Error())
		}
		shiftKC, _, _ := km.resolve(xkShiftL)
		runes := []rune(a.Text)
		for i, r := range runes {
			kc, shift, restore, kerr := km.ensureKeysym(c, keysymForRune(r))
			if kerr != nil {
				return "", &ToolError{Code: "invalid_args", Message: kerr.Error()}
			}
			if shift && shiftKC != 0 {
				xKeyEvent(c, shiftKC, true)
			}
			xKeyEvent(c, kc, true)
			xKeyEvent(c, kc, false)
			if shift && shiftKC != 0 {
				xKeyEvent(c, shiftKC, false)
			}
			if restore != nil && (i%8 == 7 || i == len(runes)-1) {
				// Flush batches before restoring temporary keycodes so server processes them in order.
				_ = xRoundTrip(c)
				restore()
			}
		}
		if err := xRoundTrip(c); err != nil {
			return fail("X11 type text failed: " + err.Error())
		}
		return fmt.Sprintf("typed %d chars", len(runes)), nil
	case "hotkey":
		if err := xtest.Init(c); err != nil {
			return fail("XTEST extension unavailable: " + err.Error())
		}
		km, kerr := buildXKeyMap(c)
		if kerr != nil {
			return fail("GetKeyboardMapping failed: " + kerr.Error())
		}
		var mods []int
		mainKC := 0
		hasMain := false
		var restoreFns []func()
		defer func() {
			for _, f := range restoreFns {
				f()
			}
		}()
		for _, kn := range a.Keys {
			ks, ok := lookupLinuxKeysym(kn)
			if !ok {
				return "", &ToolError{Code: "invalid_args", Message: "unknown key in hotkey: " + kn}
			}
			kc, _, restore, kerr := km.ensureKeysym(c, ks)
			if kerr != nil {
				return "", &ToolError{Code: "invalid_args", Message: kerr.Error()}
			}
			if restore != nil {
				restoreFns = append(restoreFns, restore)
			}
			low := strings.ToLower(strings.TrimSpace(kn))
			isMod := low == "ctrl" || low == "control" || low == "alt" || low == "shift" || low == "win" || low == "super" || low == "meta" || low == "cmd"
			if isMod {
				mods = append(mods, kc)
			} else {
				if hasMain {
					return "", &ToolError{Code: "invalid_args", Message: "hotkey supports multiple modifiers plus one main key"}
				}
				mainKC = kc
				hasMain = true
			}
		}
		_ = xRoundTrip(c) // ensure temporary mappings applied first
		for _, m := range mods {
			xKeyEvent(c, m, true)
		}
		if hasMain {
			xKeyEvent(c, mainKC, true)
			xKeyEvent(c, mainKC, false)
		}
		for i := len(mods) - 1; i >= 0; i-- {
			xKeyEvent(c, mods[i], false)
		}
		if err := xRoundTrip(c); err != nil {
			return fail("X11 hotkey failed: " + err.Error())
		}
		return "hotkey sent", nil
	}
	return "", &ToolError{Code: "invalid_args", Message: "unsupported input action"}
}
