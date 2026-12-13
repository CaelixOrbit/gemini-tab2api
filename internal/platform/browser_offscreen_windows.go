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
	procGetWindow                = user32.NewProc("GetWindow")
	procGetClassNameW            = user32.NewProc("GetClassNameW")
	procIsWindowVisible          = user32.NewProc("IsWindowVisible")
	procIsIconic                 = user32.NewProc("IsIconic")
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
	gwlStyle    = int32(-16)
	gwlExStyle  = int32(-20)
	offscreenAt = int32(-32000)
)

const (
	gwOwner         = 4
	wsCaption       = 0x00C00000
	wsThickFrame    = 0x00040000
	wsExToolWindow  = 0x00000080
	wsExAppWindow   = 0x00040000
	swpNoSize       = 0x0001
	swpNoZOrder     = 0x0004
	swpNoActivate   = 0x0010
	swpNoOwnerZ     = 0x0200
	swpFrameChanged = 0x0020
	swHide          = 0
	swShow          = 5
	swRestore       = 9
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

// Chromium menus and address-bar popups can share the browser's window class.
// Test the normal frame style, since moveOffscreen changes the extended style.
func isBrowserFrame(hwnd windows.HWND) bool {
	owner, _, _ := procGetWindow.Call(uintptr(hwnd), gwOwner)
	if owner != 0 {
		return false
	}
	style, _, _ := procGetWindowLongPtrW.Call(uintptr(hwnd), uintptr(uint32(gwlStyle)))
	const frame = wsCaption | wsThickFrame
	if style&frame != frame {
		return false
	}
	var class [64]uint16
	n, _, _ := procGetClassNameW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
	return windows.UTF16ToString(class[:n]) == "Chrome_WidgetWin_1"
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
	if minimized, _, _ := procIsIconic.Call(uintptr(hwnd)); minimized != 0 {
		procShowWindow.Call(uintptr(hwnd), swRestore)
	}
	screenW, _, _ := procGetSystemMetrics.Call(smCXScreen)
	screenH, _, _ := procGetSystemMetrics.Call(smCYScreen)
	x := (int(screenW) - mainWidth) / 2
	y := (int(screenH) - mainHeight) / 2
	index := uintptr(uint32(gwlExStyle))
	style, _, _ := procGetWindowLongPtrW.Call(uintptr(hwnd), index)
	desired := (style &^ wsExToolWindow) | wsExAppWindow
	if desired != style {
		// Re-showing the window lets the shell restore its taskbar button.
		procShowWindow.Call(uintptr(hwnd), swHide)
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

type browserWindows struct {
	mu     sync.Mutex
	helper *windowHelper
	closed bool
}

type windowHelper struct {
	pid        uint32
	mu         sync.Mutex
	main       map[windows.HWND]bool
	mainHidden bool
	stop       chan struct{}
	done       chan struct{}
}

func (h *windowHelper) mainWindows() []windows.HWND {
	var result []windows.HWND
	for hwnd := range h.main {
		if windowProcess(hwnd) != h.pid {
			delete(h.main, hwnd)
		} else if windowVisible(hwnd) {
			result = append(result, hwnd)
		}
	}
	if len(result) == 0 {
		for _, hwnd := range topLevelWindows() {
			if windowProcess(hwnd) == h.pid && windowVisible(hwnd) && isBrowserFrame(hwnd) {
				h.main[hwnd] = true
				result = append(result, hwnd)
			}
		}
	}
	return result
}

func (h *windowHelper) loop() {
	defer close(h.done)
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
		if !h.mainHidden && (h.main[hwnd] || !isBrowserFrame(hwnd)) {
			continue
		}
		moveOffscreen(hwnd)
		if taskbar != nil {
			taskbar.deleteTab(hwnd)
		}
	}
}

func (h *windowHelper) hideMain() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	windows := h.mainWindows()
	if len(windows) == 0 {
		return false
	}
	h.mainHidden = true
	for _, hwnd := range windows {
		moveOffscreen(hwnd)
	}
	return true
}

func (h *windowHelper) showMain() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	windows := h.mainWindows()
	if len(windows) == 0 {
		return false
	}
	h.mainHidden = false
	for _, hwnd := range windows {
		showMainCenter(hwnd)
	}
	return true
}

func (b *ManagedBrowser) offscreenHelperLocked() *windowHelper {
	if b.offscreen.closed {
		return nil
	}
	select {
	case <-b.done:
		return nil
	default:
	}

	if b.offscreen.helper == nil {
		helper := &windowHelper{
			pid:  uint32(b.PID),
			main: make(map[windows.HWND]bool),
			stop: make(chan struct{}),
			done: make(chan struct{}),
		}
		if len(helper.mainWindows()) == 0 {
			return nil
		}
		b.offscreen.helper = helper
		go helper.loop()
	}
	return b.offscreen.helper
}

func (b *ManagedBrowser) StartOffscreen() {
	b.offscreen.mu.Lock()
	defer b.offscreen.mu.Unlock()
	b.offscreenHelperLocked()
}

func (b *ManagedBrowser) HideMain() bool {
	b.offscreen.mu.Lock()
	defer b.offscreen.mu.Unlock()
	helper := b.offscreenHelperLocked()
	return helper != nil && helper.hideMain()
}

func (b *ManagedBrowser) ShowMain() bool {
	b.offscreen.mu.Lock()
	defer b.offscreen.mu.Unlock()
	helper := b.offscreenHelperLocked()
	return helper != nil && helper.showMain()
}

func (b *ManagedBrowser) stopOffscreen() {
	b.offscreen.mu.Lock()
	defer b.offscreen.mu.Unlock()
	b.offscreen.closed = true
	if helper := b.offscreen.helper; helper != nil {
		close(helper.stop)
		<-helper.done
		b.offscreen.helper = nil
	}
}
