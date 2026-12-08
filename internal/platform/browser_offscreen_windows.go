//go:build windows

package platform

import (
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procGetWindowLongPtrW        = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW        = user32.NewProc("SetWindowLongPtrW")
	procSetWindowPos             = user32.NewProc("SetWindowPos")
	procShowWindow               = user32.NewProc("ShowWindow")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
)

var (
	gwlExStyle  = int32(-20)
	offscreenAt = int32(-32000)
)

const (
	wsExToolWindow  = 0x00000080
	wsExAppWindow   = 0x00040000
	swpNoSize       = 0x0001
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpNoOwnerZ     = 0x0200
	swpFrameChanged = 0x0020
	swShow          = 5
	smCXScreen      = 0
	smCYScreen      = 1
	mainWidth       = 1024
	mainHeight      = 640
)

var (
	enumMu   sync.Mutex
	enumSink []windows.HWND
)

func enumWindowProc(hwnd windows.HWND, _ uintptr) uintptr {
	enumSink = append(enumSink, hwnd)
	return 1
}

var enumWindowCallback = syscall.NewCallback(enumWindowProc)

func topLevelWindows() []windows.HWND {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumSink = enumSink[:0]
	procEnumWindows.Call(enumWindowCallback, 0)
	result := make([]windows.HWND, len(enumSink))
	copy(result, enumSink)
	return result
}

func windowProcess(hwnd windows.HWND) uint32 {
	var pid uint32
	procGetWindowThreadProcessId.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&pid)))
	return pid
}

func windowVisible(hwnd windows.HWND) bool {
	ok, _, _ := procIsWindowVisible.Call(uintptr(hwnd))
	return ok != 0
}

func moveOffscreen(hwnd windows.HWND) {
	index := uintptr(uint32(gwlExStyle))
	style, _, _ := procGetWindowLongPtrW.Call(uintptr(hwnd), index)
	desired := (style | wsExToolWindow) &^ wsExAppWindow
	if desired != style {
		procSetWindowLongPtrW.Call(uintptr(hwnd), index, desired)
	}
	x := uintptr(uint32(offscreenAt))
	procSetWindowPos.Call(uintptr(hwnd), 0, x, x, 0, 0,
		uintptr(swpNoSize|swpNoZOrder|swpNoActivate|swpNoOwnerZ|swpFrameChanged))
}

func showMainCenter(hwnd windows.HWND) {
	screenW, _, _ := procGetSystemMetrics.Call(smCXScreen)
	screenH, _, _ := procGetSystemMetrics.Call(smCYScreen)
	x := (int(screenW) - mainWidth) / 2
	y := (int(screenH) - mainHeight) / 2
	index := uintptr(uint32(gwlExStyle))
	style, _, _ := procGetWindowLongPtrW.Call(uintptr(hwnd), index)
	desired := (style &^ wsExToolWindow) | wsExAppWindow
	if desired != style {
		procSetWindowLongPtrW.Call(uintptr(hwnd), index, desired)
	}
	procSetWindowPos.Call(uintptr(hwnd), 0, uintptr(x), uintptr(y), mainWidth, mainHeight,
		uintptr(swpNoZOrder|swpNoActivate|swpFrameChanged))
	procShowWindow.Call(uintptr(hwnd), swShow)
	procSetForegroundWindow.Call(uintptr(hwnd))
}

func processTree(root uint32) map[uint32]bool {
	owned := map[uint32]bool{root: true}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return owned
	}
	defer windows.CloseHandle(snapshot)
	parents := make(map[uint32]uint32)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		parents[entry.ProcessID] = entry.ParentProcessID
	}
	for changed := true; changed; {
		changed = false
		for pid, parent := range parents {
			if owned[parent] && !owned[pid] {
				owned[pid] = true
				changed = true
			}
		}
	}
	return owned
}

type windowHelper struct {
	pid  uint32
	mu   sync.Mutex
	main map[windows.HWND]bool
	stop chan struct{}
	once sync.Once
}

func newWindowHelper(pid uint32) *windowHelper {
	return &windowHelper{pid: pid, main: make(map[windows.HWND]bool), stop: make(chan struct{})}
}

func (h *windowHelper) start() {
	for _, hwnd := range topLevelWindows() {
		if windowProcess(hwnd) == h.pid && windowVisible(hwnd) {
			h.main[hwnd] = true
		}
	}
	go h.loop()
}

func (h *windowHelper) loop() {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C:
			h.sweep()
		}
	}
}

func (h *windowHelper) sweep() {
	owned := processTree(h.pid)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, hwnd := range topLevelWindows() {
		if !owned[windowProcess(hwnd)] || h.main[hwnd] || !windowVisible(hwnd) {
			continue
		}
		moveOffscreen(hwnd)
	}
}

func (h *windowHelper) hideMain() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for hwnd := range h.main {
		if windowVisible(hwnd) {
			moveOffscreen(hwnd)
		}
	}
}

func (h *windowHelper) showMain() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for hwnd := range h.main {
		showMainCenter(hwnd)
	}
}

func (h *windowHelper) close() {
	h.once.Do(func() { close(h.stop) })
}

var windowHelpers sync.Map

func (b *ManagedBrowser) StartOffscreen() {
	helper := newWindowHelper(uint32(b.PID))
	helper.start()
	windowHelpers.Store(b, helper)
}

func (b *ManagedBrowser) HideMain() {
	if value, ok := windowHelpers.Load(b); ok {
		value.(*windowHelper).hideMain()
	}
}

func (b *ManagedBrowser) ShowMain() {
	if value, ok := windowHelpers.Load(b); ok {
		value.(*windowHelper).showMain()
	}
}

func (b *ManagedBrowser) stopOffscreen() {
	if value, ok := windowHelpers.LoadAndDelete(b); ok {
		value.(*windowHelper).close()
	}
}
