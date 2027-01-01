//go:build windows

package executor

import (
	"encoding/binary"
	"testing"
	"unsafe"

	"github.com/ethanfly/remote-agent/proto"
)

func TestPhysicalPointerAndWheel(t *testing.T) {
	for _, size := range []int{1080, 1920, 2560, 3440, 4480, 7680} {
		const origin = -2560
		for x := origin - 1; x <= origin+size; x++ {
			pos := int(absoluteAxis(x, origin, size))
			if pos < 0 || pos > 65535 || origin+pos*size/65536 != min(max(x, origin), origin+size-1) {
				t.Fatalf("pixel %d on %d-wide desktop mapped to %d", x, size, pos)
			}
		}
	}
	// Build the native INPUT structures only. Never inject a real mouse event.
	args := proto.InputControlArgs{Action: "wheel", Delta: -2}
	current := wheelEvents(args)
	if len(current) != 1 || current[0].U.Mi.DwFlags != mouseeventfWheel || int32(current[0].U.Mi.MouseData) != -240 {
		t.Fatalf("current-cursor wheel: %+v", current)
	}
	args.WheelAtPoint = true
	for _, x := range []float64{0, -850, 700} {
		args.X = x
		events := wheelEvents(args)
		if len(events) != 2 || events[0] != absMouseEvent(x, 0) || events[1] != current[0] {
			t.Fatalf("targeted wheel: %+v", events)
		}
	}
}

func TestWinInputUnionLayoutMatchesWin32(t *testing.T) {
	// C INPUT union layout:
	// x64: type at 0 (4B) + pad (4B), union at 8, sizeof(INPUT)=40
	// x86: type at 0 (4B), union at 4, sizeof(INPUT)=28
	wantSize := uintptr(28)
	wantUOffset := uintptr(4)
	if unsafe.Sizeof(uintptr(0)) == 8 {
		wantSize = 40
		wantUOffset = 8
	}
	if got := unsafe.Sizeof(winInput{}); got != wantSize {
		t.Fatalf("sizeof(winInput)=%d, want %d (Windows SendInput rejects cbSize mismatch)", got, wantSize)
	}
	if got := unsafe.Offsetof(winInput{}.U); got != wantUOffset {
		t.Fatalf("offsetof(U)=%d, want %d", got, wantUOffset)
	}

	// Keyboard virtual-key event: WVk must be written at byte offset 8 (x64) of the INPUT struct.
	kev := keyVKEvent(0x41, true, true)
	raw := (*[40]byte)(unsafe.Pointer(&kev))
	vkOffset := int(wantUOffset)
	if got := binary.LittleEndian.Uint16(raw[vkOffset : vkOffset+2]); got != 0x41 {
		t.Fatalf("key event WVk at offset %d = 0x%x, want 0x41", vkOffset, got)
	}
	// dwFlags for KEYBDINPUT sits at offset U+4 (4 bytes after WVk/WScan).
	flagsOff := vkOffset + 4
	flags := binary.LittleEndian.Uint32(raw[flagsOff : flagsOff+4])
	if flags&(keyeventfExtendedKey|keyeventfKeyUp) != (keyeventfExtendedKey | keyeventfKeyUp) {
		t.Fatalf("key event dwFlags=0x%x at offset %d, missing extended/up bits", flags, flagsOff)
	}

	// Unicode event: WScan at offset U+2.
	uev := keyUnicodeEvent(0x4E2D, false) // 中
	uraw := (*[40]byte)(unsafe.Pointer(&uev))
	if got := binary.LittleEndian.Uint16(uraw[vkOffset+2 : vkOffset+4]); got != 0x4E2D {
		t.Fatalf("unicode event WScan at offset %d = 0x%x, want 0x4E2D", vkOffset+2, got)
	}
	uflags := binary.LittleEndian.Uint32(uraw[flagsOff : flagsOff+4])
	if uflags&keyeventfUnicode == 0 {
		t.Fatalf("unicode event dwFlags=0x%x missing KEYEVENTF_UNICODE", uflags)
	}

	// Mouse move event: dx at U+0, dy at U+4, dwFlags at U+12.
	mev := absMouseEvent(0, 0)
	mraw := (*[40]byte)(unsafe.Pointer(&mev))
	mflags := binary.LittleEndian.Uint32(mraw[vkOffset+12 : vkOffset+16])
	if mflags&(mouseeventfMove|mouseeventfAbsolute|mouseeventfVirtualDesk) != (mouseeventfMove | mouseeventfAbsolute | mouseeventfVirtualDesk) {
		t.Fatalf("mouse event dwFlags=0x%x at offset %d unexpected", mflags, vkOffset+12)
	}
	// Ensure unused tail bytes of keyboard INPUT are zero (no adjacent garbage overlaid).
	for i := 32; i < int(wantSize); i++ {
		if kevBytes := raw[i]; kevBytes != 0 {
			t.Fatalf("keyboard INPUT tail byte %d is non-zero: %d", i, kevBytes)
		}
	}
}
