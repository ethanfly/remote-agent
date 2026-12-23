//go:build !windows

package executor

func checkInteractiveDesktop() error { return nil }
