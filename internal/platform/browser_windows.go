//go:build windows

package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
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
	mu  sync.Mutex
	job windows.Handle
}

func (b *ManagedBrowser) start(ctx context.Context, args []string, extensionDir, extensionID, startURL string) error {
	extensionDir, err := filepath.Abs(extensionDir)
	if err != nil {
		return err
	}
	portFile := filepath.Join(b.ProfileDir, "DevToolsActivePort")
	if err := os.Remove(portFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale DevToolsActivePort: %w", err)
	}
	args = append(args, "--remote-debugging-port=0", "--enable-unsafe-extension-debugging")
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
	b.stop = p.stop
	go p.wait(info.Process, b.done)

	startupCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	endpoint, err := waitForDevTools(startupCtx, portFile, b.done)
	if err == nil {
		err = loadAndOpen(startupCtx, endpoint, extensionDir, extensionID, startURL)
	}
	if err != nil {
		return errors.Join(err, b.Close())
	}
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
	_ = p.stop()
	windows.CloseHandle(process)
	close(done)
}

func waitForDevTools(ctx context.Context, portFile string, done <-chan struct{}) (string, error) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, err := os.ReadFile(portFile)
		if err == nil {
			portLine, path, ok := strings.Cut(strings.TrimSpace(string(data)), "\n")
			if ok && path != "" {
				port, err := strconv.ParseUint(strings.TrimSpace(portLine), 10, 16)
				if err != nil || port == 0 || !strings.HasPrefix(path, "/devtools/browser/") {
					return "", errors.New("invalid browser endpoint in DevToolsActivePort")
				}
				endpoint := url.URL{Scheme: "ws", Host: "127.0.0.1:" + strconv.FormatUint(port, 10), Path: path}
				return endpoint.String(), nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("read DevToolsActivePort: %w", err)
		}
		select {
		case <-done:
			return "", errors.New("browser exited before publishing DevToolsActivePort")
		case <-ctx.Done():
			return "", fmt.Errorf("wait for DevToolsActivePort: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func loadAndOpen(ctx context.Context, endpoint, extensionDir, extensionID, startURL string) error {
	conn, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	})
	if err != nil {
		return fmt.Errorf("open loopback DevTools WebSocket: %w", err)
	}
	defer conn.CloseNow()
	var extension struct {
		ID string `json:"id"`
	}
	if err := startupCommand(ctx, conn, 1, "Extensions.loadUnpacked", map[string]string{"path": extensionDir}, &extension); err != nil {
		return err
	}
	if extension.ID != extensionID {
		return fmt.Errorf("loaded extension ID %q, expected %q", extension.ID, extensionID)
	}
	var target struct {
		ID string `json:"targetId"`
	}
	if err := startupCommand(ctx, conn, 2, "Target.createTarget", map[string]string{"url": startURL}, &target); err != nil {
		return err
	}
	if target.ID == "" {
		return errors.New("Target.createTarget returned no target ID")
	}
	return nil
}

func startupCommand(ctx context.Context, conn *websocket.Conn, id int, method string, params map[string]string, result any) error {
	if err := wsjson.Write(ctx, conn, struct {
		ID     int               `json:"id"`
		Method string            `json:"method"`
		Params map[string]string `json:"params"`
	}{id, method, params}); err != nil {
		return fmt.Errorf("send %s: %w", method, err)
	}
	for {
		var reply struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := wsjson.Read(ctx, conn, &reply); err != nil {
			return fmt.Errorf("read %s reply: %w", method, err)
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
