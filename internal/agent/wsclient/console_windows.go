package wsclient

import (
	"os"
	"path/filepath"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

type nativeConsole struct{ handle, job windows.Handle }

func (c *terminalConsole) open(cols, rows int) error {
	for _, name := range []string{"CreatePseudoConsole", "ResizePseudoConsole", "ClosePseudoConsole"} {
		if err := windows.NewLazySystemDLL("kernel32.dll").NewProc(name).Find(); err != nil {
			return err
		}
	}
	reader, input, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	output, writer, err := os.Pipe()
	if err != nil {
		input.Close()
		return err
	}
	defer writer.Close()
	size := windows.Coord{X: int16(cols), Y: int16(rows)}
	err = windows.CreatePseudoConsole(size, windows.Handle(reader.Fd()), windows.Handle(writer.Fd()), 0, &c.native.handle)
	if err != nil {
		input.Close()
		output.Close()
		return err
	}
	c.input, c.output = input, output
	return nil
}

func (c *terminalConsole) resizeNative(cols, rows int) error {
	return windows.ResizePseudoConsole(c.native.handle, windows.Coord{X: int16(cols), Y: int16(rows)})
}
func (c *terminalConsole) closeNative() {
	if c.native.job != 0 {
		windows.CloseHandle(c.native.job)
	}
	windows.ClosePseudoConsole(c.native.handle)
}

func (c *terminalConsole) startNative(dir string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	shell := filepath.Join(system, "cmd.exe")
	app, err := windows.UTF16PtrFromString(shell)
	if err != nil {
		return err
	}
	// Let ConPTY bind all three standard handles, including those inherited by child processes.
	args, err := windows.UTF16PtrFromString(windows.EscapeArg(shell) + " /D")
	if err != nil {
		return err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attributes, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	defer attributes.Delete()
	// The ConPTY attribute takes the opaque HPCON value directly.
	update := windows.NewLazySystemDLL("kernel32.dll").NewProc("UpdateProcThreadAttribute")
	ok, _, updateErr := update.Call(uintptr(unsafe.Pointer(attributes.List())), 0, windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, uintptr(c.native.handle), unsafe.Sizeof(c.native.handle), 0, 0)
	if ok == 0 {
		return updateErr
	}
	var startup windows.StartupInfoEx
	startup.Cb = uint32(unsafe.Sizeof(startup))
	// Explicit NULL handles prevent Windows from copying any redirected
	// daemon handles. The console subsystem supplies the ConPTY handles.
	startup.Flags = windows.STARTF_USESTDHANDLES
	startup.ProcThreadAttributeList = attributes.List()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	c.native.job = job
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}
	var process windows.ProcessInformation
	// Suspend until the job owns the process, including any future children.
	root := filepath.Dir(system)
	env := utf16.Encode([]rune("ComSpec=" + shell + "\x00PATH=" + system + ";" + root + "\x00PROMPT=$G$S\x00SystemRoot=" + root + "\x00USERPROFILE=" + dir + "\x00WINDIR=" + root + "\x00\x00"))
	err = windows.CreateProcess(app, args, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT|windows.CREATE_SUSPENDED|windows.CREATE_UNICODE_ENVIRONMENT, &env[0], cwd, &startup.StartupInfo, &process)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process.Thread)
	err = windows.AssignProcessToJobObject(job, process.Process)
	if err == nil {
		_, err = windows.ResumeThread(process.Thread)
	}
	if err != nil {
		windows.TerminateProcess(process.Process, 1)
		windows.CloseHandle(process.Process)
		return err
	}
	go func() {
		defer windows.CloseHandle(process.Process)
		windows.WaitForSingleObject(process.Process, windows.INFINITE)
		c.session.cancel()
	}()
	return nil
}
