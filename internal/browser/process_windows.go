//go:build windows

package browser

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

type browserProcess struct {
	mu  sync.Mutex
	job windows.Handle
}

func (b *ManagedBrowser) start(args []string) error {
	app, err := windows.UTF16PtrFromString(b.Path)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(windows.ComposeCommandLine(append([]string{b.Path}, args...)))
	if err != nil {
		return err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer closeHandle(&job)

	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	var pin runtime.Pinner
	pin.Pin(&limits)
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	pin.Unpin()
	if err != nil {
		return err
	}

	var info windows.ProcessInformation
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{}))}
	if err := windows.CreateProcess(app, line, nil, nil, false, windows.CREATE_SUSPENDED, nil, nil, &startup, &info); err != nil {
		return err
	}
	defer closeHandle(&info.Thread)
	started := false
	defer func() {
		if !started {
			if windows.TerminateProcess(info.Process, 1) == nil {
				windows.WaitForSingleObject(info.Process, windows.INFINITE)
			}
			windows.CloseHandle(info.Process)
		}
	}()
	if err := windows.AssignProcessToJobObject(job, info.Process); err != nil {
		return fmt.Errorf("assign browser to job object: %w", err)
	}
	if _, err := windows.ResumeThread(info.Thread); err != nil {
		return err
	}
	closeHandle(&info.Thread)
	p := &browserProcess{job: job}
	job = 0
	started = true
	b.PID = int(info.ProcessId)
	b.kill = p.closeJob
	go p.wait(info.Process, b.done)
	return nil
}

func closeHandle(handle *windows.Handle) {
	if *handle != 0 {
		windows.CloseHandle(*handle)
		*handle = 0
	}
}

func (p *browserProcess) wait(process windows.Handle, done chan struct{}) {
	windows.WaitForSingleObject(process, windows.INFINITE)
	_ = p.closeJob()
	windows.CloseHandle(process)
	close(done)
}

func (p *browserProcess) closeJob() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job == 0 {
		return nil
	}
	if err := windows.CloseHandle(p.job); err != nil {
		return err
	}
	p.job = 0
	return nil
}

var procPostMessage = user32.NewProc("PostMessageW")

func (b *ManagedBrowser) requestClose() {
	const wmClose = 0x0010
	for _, hwnd := range topLevelWindows() {
		if windowProcess(hwnd) == uint32(b.PID) && isBrowserFrame(hwnd) {
			procPostMessage.Call(uintptr(hwnd), wmClose, 0, 0)
		}
	}
}
