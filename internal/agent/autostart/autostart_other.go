//go:build !windows

package autostart

import "errors"

func Install(configPath string) error {
	return errors.New("autostart install is currently implemented for Windows Scheduled Tasks; use systemd --user on Linux or launchd on macOS")
}

func Uninstall() error {
	return errors.New("autostart uninstall is currently implemented for Windows")
}
