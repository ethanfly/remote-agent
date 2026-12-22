//go:build windows

package autostart

import (
	"fmt"
	"os"
	"os/exec"
)

const taskName = "RemoteAgentDaemon"

// Install registers agentd to run at current user logon (NOT as Session 0 SYSTEM
// service), preserving user PATH, Git credentials, SSH keys, and tray UI.
func Install(configPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	tr := fmt.Sprintf(`"%s" run`, exe)
	if configPath != "" {
		tr = fmt.Sprintf(`"%s" run --config "%s"`, exe, configPath)
	}
	cmd := exec.Command("schtasks", "/Create", "/F", "/TN", taskName, "/SC", "ONLOGON", "/RL", "LIMITED", "/TR", tr)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks create failed: %s: %w", string(out), err)
	}
	return nil
}

func Uninstall() error {
	cmd := exec.Command("schtasks", "/Delete", "/F", "/TN", taskName)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks delete failed: %s: %w", string(out), err)
	}
	return nil
}
