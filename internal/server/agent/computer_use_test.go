package agent

import "testing"

func TestDesktopSteps(t *testing.T) {
	for _, body := range []string{
		`"action":"click","x":0,"y":0`, `"action":"move","x":99,"y":49`, `"action":"key","key":"tab"`, `"action":"wheel","delta":-5`, `"action":"type","text":"文件"`, `"action":"stop"`,
	} {
		if _, err := parseDesktopStep(`{"reason":"测试",`+body+`}`, 100, 50); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
	for _, body := range []string{
		`"action":"click","x":0`, `"action":"move","x":100,"y":2`, `"action":"click","x":-1,"y":2`, `"action":"click","x":1.2,"y":0`, `"action":"key","key":"ctrl"`, `"action":"hotkey"`, `"action":"type","text":"a\nb"`, `"action":"wheel","delta":8`, `"action":"stop","command":"example"`, `"action":"key","key":"enter","text":"test"`, `"action":"stop"},{"action":"stop"`,
	} {
		if _, err := parseDesktopStep(`{"reason":"测试",`+body+`}`, 100, 50); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
}
