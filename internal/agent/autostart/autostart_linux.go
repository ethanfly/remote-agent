//go:build linux

package autostart

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

const unitName = "remote-agent.service"

func systemdQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

func buildUnit(exe, configPath, runAs, home string) []byte {
	args := []string{systemdQuote(exe), "run", "--no-tray"}
	if configPath != "" {
		args = append(args, "--config", systemdQuote(configPath))
	}
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=Remote Agent Daemon\nAfter=network-online.target\nWants=network-online.target\nStartLimitIntervalSec=0\n\n[Service]\nType=simple\n")
	if runAs != "" {
		b.WriteString("User=" + runAs + "\n")
	}
	if home != "" {
		b.WriteString("Environment=" + systemdQuote("HOME="+home) + "\n")
	}
	b.WriteString("ExecStart=" + strings.Join(args, " ") + "\nRestart=always\nRestartSec=5\n\n[Install]\nWantedBy=multi-user.target\n")
	return []byte(b.String())
}

func hasSystemd() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return false
	}
	return true
}

// Install registers agentd to start on boot. Root installs a system service;
// regular users get a systemd --user unit (with best-effort linger), falling
// back to passwordless sudo for a system service when available.
func Install(configPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return InstallForBinary(exe, configPath)
}

func InstallForBinary(exe, configPath string) error {
	if !hasSystemd() {
		return fmt.Errorf("systemd is not running; cannot install autostart service")
	}
	exe, err := filepath.Abs(exe)
	if err != nil {
		return err
	}
	if configPath != "" {
		if abs, err := filepath.Abs(configPath); err == nil {
			configPath = abs
		}
	}
	if os.Geteuid() == 0 {
		if err := writeSystemUnit(exe, configPath, "", "/root"); err != nil {
			return err
		}
		if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl daemon-reload failed: %s: %w", strings.TrimSpace(string(out)), err)
		}
		if out, err := exec.Command("systemctl", "enable", "--now", unitName).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl enable --now failed: %s: %w", strings.TrimSpace(string(out)), err)
		}
		return nil
	}

	u, _ := user.Current()
	username := ""
	home := ""
	if u != nil {
		username = u.Username
		home = u.HomeDir
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if username == "" {
		username = os.Getenv("USER")
	}
	unitDir := filepath.Join(home, ".config", "systemd", "user")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		return err
	}
	unitPath := filepath.Join(unitDir, unitName)
	if err := os.WriteFile(unitPath, buildUnit(exe, configPath, "", home), 0o644); err != nil {
		return err
	}
	startErr := func() error {
		if out, err := exec.Command("systemctl", "--user", "daemon-reload").CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		if out, err := exec.Command("systemctl", "--user", "enable", "--now", unitName).CombinedOutput(); err != nil {
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return nil
	}()
	if startErr == nil {
		// Best effort: survive logout/reboot. May require admin privileges on some distros.
		arg := username
		if username == "" {
			arg = os.Getenv("USER")
		}
		if arg != "" {
			_ = exec.Command("loginctl", "enable-linger", arg).Run()
		}
		return nil
	}

	// Try system service through passwordless sudo so the daemon starts at boot
	// without relying on systemd --user session availability.
	if username != "" {
		if err := writeSystemUnitWithSudo(exe, configPath, username, home); err == nil {
			return nil
		}
	}
	return fmt.Errorf("systemd user service failed: %v", startErr)
}

func writeSystemUnit(exe, configPath, runAs, home string) error {
	unit := buildUnit(exe, configPath, runAs, home)
	if err := os.WriteFile("/etc/systemd/system/"+unitName, unit, 0o644); err != nil {
		return err
	}
	return nil
}

func writeSystemUnitWithSudo(exe, configPath, runAs, home string) error {
	if out, err := exec.Command("sudo", "-n", "true").CombinedOutput(); err != nil {
		return fmt.Errorf("sudo unavailable: %s", strings.TrimSpace(string(out)))
	}
	unit := buildUnit(exe, configPath, runAs, home)
	tmp, err := os.CreateTemp("", "remote-agent-unit-*.service")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(unit); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	cmd := exec.Command("sudo", "-n", "cp", tmpName, "/etc/systemd/system/"+unitName)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("sudo cp unit failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("sudo", "-n", "systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("sudo daemon-reload failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("sudo", "-n", "systemctl", "enable", "--now", unitName).CombinedOutput(); err != nil {
		return fmt.Errorf("sudo enable failed: %s", strings.TrimSpace(string(out)))
	}
	_ = exec.Command("systemctl", "--user", "disable", unitName).Run()
	// Remove the per-user unit written earlier; leave file errors non-fatal.
	if home != "" {
		_ = os.Remove(filepath.Join(home, ".config", "systemd", "user", unitName))
	}
	return nil
}

// LaunchSilent starts the installed service in the background.
func LaunchSilent(exe, configPath string) error {
	if os.Geteuid() == 0 {
		if out, err := exec.Command("systemctl", "start", unitName).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl start failed: %s: %w", strings.TrimSpace(string(out)), err)
		}
		return nil
	}
	if out, err := exec.Command("systemctl", "--user", "start", unitName).CombinedOutput(); err == nil {
		return nil
	} else if hasSystemd() {
		// If a system unit exists for this user, root-level start may still work only with sudo.
		if err := exec.Command("sudo", "-n", "systemctl", "start", unitName).Run(); err == nil {
			return nil
		}
		_ = out
	}
	return InstallForBinary(exe, configPath)
}

func Uninstall() error {
	if os.Geteuid() == 0 {
		_, _ = exec.Command("systemctl", "disable", "--now", unitName).CombinedOutput()
		if err := os.Remove("/etc/systemd/system/" + unitName); err != nil && !os.IsNotExist(err) {
			return err
		}
		_ = exec.Command("systemctl", "daemon-reload").Run()
		return nil
	}
	_, _ = exec.Command("systemctl", "--user", "disable", "--now", unitName).CombinedOutput()
	home, _ := os.UserHomeDir()
	if home != "" {
		_ = os.Remove(filepath.Join(home, ".config", "systemd", "user", unitName))
		_, _ = exec.Command("systemctl", "--user", "daemon-reload").CombinedOutput()
	}
	// Remove optional root-installed unit if passwordless sudo is available.
	if exec.Command("sudo", "-n", "true").Run() == nil {
		_, _ = exec.Command("sudo", "-n", "systemctl", "disable", "--now", unitName).CombinedOutput()
		_ = exec.Command("sudo", "-n", "rm", "-f", "/etc/systemd/system/"+unitName).Run()
		_ = exec.Command("sudo", "-n", "systemctl", "daemon-reload").Run()
	}
	return nil
}
