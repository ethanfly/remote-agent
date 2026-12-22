//go:build windows

package winenv

import (
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	procSendMessageTOW   = user32.NewProc("SendMessageTimeoutW")
)

const (
	hwndBroadcast  = 0xffff
	wmSettingChg   = 0x001A
	smtoAbortHang  = 0x0002
)

// EnsureUserPath appends dir to HKCU\Environment\Path if not already present
// and broadcasts WM_SETTINGCHANGE so new shells pick up 'agentd' immediately.
func EnsureUserPath(dir string) (added bool, err error) {
	dir = filepath.Clean(strings.TrimSpace(dir))
	if dir == "" {
		return false, nil
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()

	cur, valType, err := k.GetStringValue("Path")
	if err != nil && err != registry.ErrNotExist {
		return false, err
	}
	if valType == 0 {
		valType = registry.EXPAND_SZ
	}

	target := strings.ToLower(strings.TrimRight(dir, `\`))
	for _, entry := range strings.Split(cur, ";") {
		norm := strings.ToLower(strings.TrimRight(filepath.Clean(strings.TrimSpace(entry)), `\`))
		if norm == target {
			return false, nil
		}
	}

	updated := dir
	if strings.TrimSpace(cur) != "" {
		updated = strings.TrimRight(cur, ";") + ";" + dir
	}
	if valType == registry.EXPAND_SZ {
		err = k.SetExpandStringValue("Path", updated)
	} else {
		err = k.SetStringValue("Path", updated)
	}
	if err != nil {
		return false, err
	}

	broadcastEnvChange()
	return true, nil
}

func broadcastEnvChange() {
	envStr, _ := windows.UTF16PtrFromString("Environment")
	var res uintptr
	_, _, _ = procSendMessageTOW.Call(
		hwndBroadcast,
		wmSettingChg,
		0,
		uintptr(unsafe.Pointer(envStr)),
		smtoAbortHang,
		2000,
		uintptr(unsafe.Pointer(&res)),
	)
}
