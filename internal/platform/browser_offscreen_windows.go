//go:build windows

package platform

import (
	"runtime"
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
	ole32                        = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx           = ole32.NewProc("CoInitializeEx")
	procCoCreateInstance         = ole32.NewProc("CoCreateInstance")
	procCoUninitialize           = ole32.NewProc("CoUninitialize")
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

var (
	clsidTaskbarList = windows.GUID{
		Data1: 0x56FDF344, Data2: 0xFD6D, Data3: 0x11D0,
		Data4: [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90},
	}
	iidTaskbarList = windows.GUID{
		Data1: 0x56FDF342, Data2: 0xFD6D, Data3: 0x11D0,
		Data4: [8]byte{0x95, 0x8A, 0x00, 0x60, 0x97, 0xC9, 0xA0, 0x90},
	}
)

const (
	coinitApartmentThreaded = 0x2
	clsctxInprocServer      = 0x1
	rpcChangedMode          = 0x80010106
)

type taskbarList struct {
	ptr         unsafe.Pointer
	initialized bool
}

func (t *taskbarList) call(index int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(t.ptr)
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(index)*unsafe.Sizeof(uintptr(0))))
	result, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(t.ptr)}, args...)...)
	return result
}

func newTaskbarList() *taskbarList {
	hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
	initialized := hr == 0
	if hr != 0 && uint32(hr) != rpcChangedMode {
		return nil
	}
	var ptr unsafe.Pointer
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidTaskbarList)), 0, clsctxInprocServer,
		uintptr(unsafe.Pointer(&iidTaskbarList)), uintptr(unsafe.Pointer(&ptr)))
	if hr != 0 || ptr == nil {
		if initialized {
			procCoUninitialize.Call()
		}
		return nil
	}
	list := &taskbarList{ptr: ptr, initialized: initialized}
	if list.call(3) != 0 {
		list.release()
		return nil
	}
	return list
}

func (t *taskbarList) deleteTab(hwnd windows.HWND) {
	t.call(5, uintptr(hwnd))
}

func (t *taskbarList) release() {
	if t.ptr == nil {
		return
	}
	t.call(2)
	t.ptr = nil
	if t.initialized {
		procCoUninitialize.Call()
	}
}

type windowHelper struct {
	pid        uint32
	mu         sync.Mutex
	main       map[windows.HWND]bool
	mainHidden bool
	stop       chan struct{}
	once       sync.Once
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
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	taskbar := newTaskbarList()
	if taskbar != nil {
		defer taskbar.release()
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-h.stop:
			return
		case <-ticker.C:
			h.sweep(taskbar)
		}
	}
}

func (h *windowHelper) sweep(taskbar *taskbarList) {
	owned := processTree(h.pid)
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, hwnd := range topLevelWindows() {
		if !owned[windowProcess(hwnd)] || !windowVisible(hwnd) {
			continue
		}
		if h.main[hwnd] && !h.mainHidden {
			continue
		}
		moveOffscreen(hwnd)
		if taskbar != nil {
			taskbar.deleteTab(hwnd)
		}
	}
}

func (h *windowHelper) hideMain() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.mainHidden = true
	for hwnd := range h.main {
		if windowVisible(hwnd) {
			moveOffscreen(hwnd)
		}
	}
}

func (h *windowHelper) showMain() {
	h.mu.Lock()
	h.mainHidden = false
	main := make([]windows.HWND, 0, len(h.main))
	for hwnd := range h.main {
		main = append(main, hwnd)
	}
	h.mu.Unlock()
	for _, hwnd := range main {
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
