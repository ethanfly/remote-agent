package wsclient

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

type nativeConsole struct {
	slave   *os.File
	process *os.Process
}

func (c *terminalConsole) open(cols, rows int) error {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	c.input, c.output = master, master
	fd := int(master.Fd())
	number, err := unix.IoctlGetUint32(fd, unix.TIOCGPTN)
	if err == nil {
		err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0)
	}
	if err == nil {
		c.native.slave, err = os.OpenFile("/dev/pts/"+strconv.FormatUint(uint64(number), 10), os.O_RDWR|unix.O_NOCTTY|unix.O_NOFOLLOW, 0)
	}
	if err == nil {
		err = c.resizeNative(cols, rows)
	}
	if err != nil {
		c.close()
	}
	return err
}

func (c *terminalConsole) resizeNative(cols, rows int) error {
	return unix.IoctlSetWinsize(int(c.input.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(cols), Row: uint16(rows)})
}
func (c *terminalConsole) closeNative() {
	if c.native.process != nil {
		_ = unix.Kill(-c.native.process.Pid, unix.SIGKILL)
	}
	if c.native.slave != nil {
		c.native.slave.Close()
	}
}

func (c *terminalConsole) startNative(dir string) error {
	cmd := exec.CommandContext(c.session.ctx, "/bin/sh", "-i")
	cmd.Dir = dir
	cmd.Env = []string{"TERM=xterm-256color", "HOME=" + dir, "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.native.slave, c.native.slave, c.native.slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return err
	}
	c.native.process = cmd.Process
	c.native.slave.Close()
	c.native.slave = nil
	go func() {
		_ = cmd.Wait()
		c.mu.Lock()
		c.native.process = nil
		c.mu.Unlock()
		c.session.cancel()
	}()
	return nil
}
