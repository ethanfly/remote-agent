//go:build windows

package autostart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func hideCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}

const taskName = "RemoteAgentDaemon"

// Install registers agentd to run silently in the background (no flashing black
// console window!) at current user logon via wscript.exe + VBScript wrapper,
// keeping user PATH, Git credentials, SSH keys, and system tray UI intact.
func Install(configPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return InstallForBinary(exe, configPath)
}

func InstallForBinary(exe, configPath string) error {
	dir := filepath.Dir(exe)
	vbsPath := filepath.Join(dir, "launch-silent.vbs")
	cmdLine := fmt.Sprintf(`""%s"" run`, exe)
	if configPath != "" {
		cmdLine = fmt.Sprintf(`""%s"" run --config ""%s""`, exe, configPath)
	}
	// VBScript Run(..., 0, False) spawns agentd with SW_HIDE (0) so zero console window flashes.
	vbs := fmt.Sprintf(
		"Set sh = CreateObject(\"WScript.Shell\")\r\nsh.CurrentDirectory = \"%s\"\r\nsh.Run \"%s\", 0, False\r\n",
		strings.ReplaceAll(dir, `"`, `""`),
		cmdLine,
	)
	if err := os.WriteFile(vbsPath, []byte(vbs), 0o644); err != nil {
		return fmt.Errorf("write silent launcher vbs: %w", err)
	}
	tr := fmt.Sprintf(`wscript.exe //B //Nologo "%s"`, vbsPath)
	cmd := exec.Command("schtasks", "/Create", "/F", "/TN", taskName, "/SC", "ONLOGON", "/RL", "LIMITED", "/TR", tr)
	hideCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks create failed: %s: %w", string(out), err)
	}
	return nil
}

// LaunchSilent starts the installed agentd immediately in the background with no console window.
func LaunchSilent(exe, configPath string) error {
	dir := filepath.Dir(exe)
	vbsPath := filepath.Join(dir, "launch-silent.vbs")
	if _, err := os.Stat(vbsPath); err == nil {
		cmd := exec.Command("wscript.exe", "//B", "//Nologo", vbsPath)
		hideCmd(cmd)
		return cmd.Start()
	}
	args := []string{"run"}
	if configPath != "" {
		args = append(args, "--config", configPath)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	hideCmd(cmd)
	return cmd.Start()
}

func Uninstall() error {
	cmd := exec.Command("schtasks", "/Delete", "/F", "/TN", taskName)
	hideCmd(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("schtasks delete failed: %s: %w", string(out), err)
	}
	return nil
}
