//go:build !windows && !linux

package autostart

import "errors"

func Install(configPath string) error {
	return errors.New("autostart install is currently implemented for Windows Scheduled Tasks; use systemd --user on Linux or launchd on macOS")
}

func InstallForBinary(exe, configPath string) error { return Install(configPath) }

func LaunchSilent(exe, configPath string) error { return Install(configPath) }

func Uninstall() error {
	return errors.New("autostart uninstall is currently implemented for Windows")
}
