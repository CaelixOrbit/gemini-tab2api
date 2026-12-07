//go:build windows

package platform

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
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
	mu       sync.Mutex
	job      windows.Handle
	commands *os.File
	replies  *os.File
}

func (b *ManagedBrowser) start(ctx context.Context, args []string, extensionDir, extensionID, startURL string) error {
	extensionDir, err := filepath.Abs(extensionDir)
	if err != nil {
		return err
	}
	var child [2]windows.Handle
	var replyHandle, commandHandle windows.Handle
	defer closeHandle(&child[0])
	defer closeHandle(&child[1])
	defer closeHandle(&replyHandle)
	defer closeHandle(&commandHandle)
	if err := windows.CreatePipe(&child[0], &commandHandle, nil, 0); err != nil {
		return fmt.Errorf("create DevTools command pipe: %w", err)
	}
	if err := windows.CreatePipe(&replyHandle, &child[1], nil, 0); err != nil {
		return fmt.Errorf("create DevTools reply pipe: %w", err)
	}
	for _, handle := range child {
		if err := windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return fmt.Errorf("allow the browser to inherit its DevTools pipe: %w", err)
		}
	}
	args = append(args,
		"--remote-debugging-pipe",
		fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", child[0], child[1]),
		"--enable-unsafe-extension-debugging",
		"about:blank",
	)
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

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return err
	}
	pin.Pin(&child[0])
	defer pin.Unpin()
	defer attrs.Delete()
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&child[0]), unsafe.Sizeof(child)); err != nil {
		return fmt.Errorf("limit inherited browser handles: %w", err)
	}
	var info windows.ProcessInformation
	startup := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	startup.Cb = uint32(unsafe.Sizeof(startup))
	flags := uint32(windows.CREATE_SUSPENDED | windows.EXTENDED_STARTUPINFO_PRESENT)
	if err := windows.CreateProcess(app, line, nil, nil, true, flags, nil, nil, &startup.StartupInfo, &info); err != nil {
		return err
	}
	closeHandle(&child[0])
	closeHandle(&child[1])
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
	p := &browserProcess{
		job:      job,
		commands: os.NewFile(uintptr(commandHandle), "DevTools command pipe"),
		replies:  os.NewFile(uintptr(replyHandle), "DevTools reply pipe"),
	}
	job, commandHandle, replyHandle = 0, 0, 0
	started = true
	b.PID = int(info.ProcessId)
	b.stop = p.stop
	go p.wait(info.Process, b.done)

	startupCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	loaded := make(chan error, 1)
	go func() { loaded <- p.loadAndOpen(extensionDir, extensionID, startURL) }()
	select {
	case err = <-loaded:
		if err == nil {
			select {
			case <-b.done:
				err = errors.New("browser exited during private DevTools startup")
			default:
				return nil
			}
		}
	case <-startupCtx.Done():
		err = fmt.Errorf("browser did not respond on its private DevTools pipe: %w", startupCtx.Err())
	case <-b.done:
		err = errors.New("browser exited during private DevTools startup")
	}
	return errors.Join(err, b.Close())
}

func closeHandle(handle *windows.Handle) {
	if *handle != 0 {
		windows.CloseHandle(*handle)
		*handle = 0
	}
}

func (p *browserProcess) wait(process windows.Handle, done chan struct{}) {
	windows.WaitForSingleObject(process, windows.INFINITE)
	_ = p.stop()
	p.commands.Close()
	p.replies.Close()
	windows.CloseHandle(process)
	close(done)
}

func (p *browserProcess) loadAndOpen(extensionDir, extensionID, startURL string) error {
	reader := bufio.NewReaderSize(p.replies, 64<<10)
	var extension struct {
		ID string `json:"id"`
	}
	if err := p.startupCommand(reader, 1, "Extensions.loadUnpacked", map[string]string{"path": extensionDir}, &extension); err != nil {
		return err
	}
	if extension.ID != extensionID {
		return fmt.Errorf("loaded extension ID %q, expected %q", extension.ID, extensionID)
	}
	var target struct {
		ID string `json:"targetId"`
	}
	if err := p.startupCommand(reader, 2, "Target.createTarget", map[string]string{"url": startURL}, &target); err != nil {
		return err
	}
	if target.ID == "" {
		return errors.New("Target.createTarget returned no target ID")
	}
	return nil
}

func (p *browserProcess) startupCommand(reader *bufio.Reader, id int, method string, params map[string]string, result any) error {
	frame, err := json.Marshal(struct {
		ID     int               `json:"id"`
		Method string            `json:"method"`
		Params map[string]string `json:"params"`
	}{id, method, params})
	if err != nil {
		return fmt.Errorf("encode %s: %w", method, err)
	}
	if _, err := p.commands.Write(append(frame, 0)); err != nil {
		return fmt.Errorf("send %s on the private DevTools pipe: %w", method, err)
	}
	for {
		frame, err := reader.ReadSlice(0)
		if err != nil {
			return fmt.Errorf("read %s reply on the private DevTools pipe: %w", method, err)
		}
		var reply struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(frame[:len(frame)-1], &reply); err != nil {
			return fmt.Errorf("decode %s reply: %w", method, err)
		}
		if reply.ID != id {
			continue
		}
		if reply.Error != nil {
			return fmt.Errorf("%s: DevTools error %d: %s", method, reply.Error.Code, reply.Error.Message)
		}
		if err := json.Unmarshal(reply.Result, result); err != nil {
			return fmt.Errorf("decode %s result: %w", method, err)
		}
		return nil
	}
}

func (p *browserProcess) stop() error {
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
