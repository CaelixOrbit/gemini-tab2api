//go:build windows

package platform

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func findBrowser(kind BrowserKind) string {
	exe, vendor, product := "chrome.exe", "Google", "Chrome"
	if kind == BrowserEdge {
		exe, vendor, product = "msedge.exe", "Microsoft", "Edge"
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		if home, err := os.UserHomeDir(); err == nil {
			local = filepath.Join(home, "AppData", "Local")
		}
	}
	roots := []string{
		os.Getenv("ProgramW6432"),
		envOr("ProgramFiles", `C:\Program Files`),
		envOr("ProgramFiles(x86)", `C:\Program Files (x86)`),
		local,
	}
	for _, root := range roots {
		if root != "" {
			path := filepath.Join(root, vendor, product, "Application", exe)
			if isBrowserFile(path) {
				return path
			}
		}
	}

	keyPath := `Software\Microsoft\Windows\CurrentVersion\App Paths\` + exe
	for _, entry := range []struct {
		root registry.Key
		view uint32
	}{
		{registry.CURRENT_USER, 0},
		{registry.LOCAL_MACHINE, registry.WOW64_64KEY},
		{registry.LOCAL_MACHINE, registry.WOW64_32KEY},
	} {
		key, err := registry.OpenKey(entry.root, keyPath, registry.QUERY_VALUE|entry.view)
		if err != nil {
			continue
		}
		path, _, err := key.GetStringValue("")
		key.Close()
		if err != nil {
			continue
		}
		path, err = registry.ExpandString(strings.Trim(strings.TrimSpace(path), `"`))
		if err == nil && isBrowserFile(path) {
			return path
		}
	}
	return ""
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

type browserProcess struct {
	mu     sync.Mutex
	handle windows.Handle
	job    windows.Handle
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
	defer func() {
		if job != 0 {
			windows.CloseHandle(job)
		}
	}()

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
	defer windows.CloseHandle(info.Thread)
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
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return err
		}
		windows.CloseHandle(job)
		job = 0
	}
	if _, err := windows.ResumeThread(info.Thread); err != nil {
		return err
	}
	p := &browserProcess{handle: info.Process, job: job}
	job = 0
	started = true
	b.PID = int(info.ProcessId)
	b.stop = p.stop
	go p.wait(b.done)
	return nil
}

func (p *browserProcess) wait(done chan struct{}) {
	windows.WaitForSingleObject(p.handle, windows.INFINITE)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job != 0 {
		windows.CloseHandle(p.job)
		p.job = 0
	}
	windows.CloseHandle(p.handle)
	p.handle = 0
	close(done)
}

func (p *browserProcess) stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.job != 0 {
		if err := windows.CloseHandle(p.job); err != nil {
			return err
		}
		p.job = 0
		return nil
	}
	if p.handle != 0 {
		if err := windows.TerminateProcess(p.handle, 1); err != nil {
			if event, _ := windows.WaitForSingleObject(p.handle, 0); event != windows.WAIT_OBJECT_0 {
				return err
			}
		}
	}
	return nil
}
