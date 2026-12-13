//go:build windows

package browser

import (
	"sync"
	"syscall"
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
	procGetWindowRect            = user32.NewProc("GetWindowRect")
	procGetAncestor              = user32.NewProc("GetAncestor")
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
	// Moving a window triggers EVENT_OBJECT_LOCATIONCHANGE itself.
	var rect windows.Rect
	if ok, _, _ := procGetWindowRect.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&rect))); ok != 0 && rect.Right < offscreenAt/2 && rect.Bottom < offscreenAt/2 {
		return
	}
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
