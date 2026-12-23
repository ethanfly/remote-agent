//go:build linux

package executor

import (
	"os"
	"sync"

	"github.com/jezek/xgb"
)

// X11 connection shared by screen.capture and input.control on Linux.
// X11 itself requires an X server session (DISPLAY). On Wayland-only sessions
// there is no global root window grab for pure X11 clients — we surface a clear
// message in that case.
var (
	xMu   sync.Mutex
	xConn *xgb.Conn
)

func getXConn() (*xgb.Conn, error) {
	if xConn != nil {
		return xConn, nil
	}
	if os.Getenv("DISPLAY") == "" {
		// Common local X11 display fallback when daemon was started outside a desktop session.
		_ = os.Setenv("DISPLAY", ":0")
	}
	c, err := xgb.NewConn()
	if err != nil {
		return nil, &ToolError{
			Code:    "exec_error",
			Message: "无法连接 X11 显示服务器（DISPLAY=" + os.Getenv("DISPLAY") + "）：" + err.Error() + "。纯 Wayland 会话不支持 X11 截屏/键鼠，请使用 X11 会话或为守护进程配置 DISPLAY。",
		}
	}
	xConn = c
	return c, nil
}

func resetXConn() {
	if xConn != nil {
		xConn.Close()
		xConn = nil
	}
}
