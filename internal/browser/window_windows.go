package browser

import (
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procSetWinEventHook = user32.NewProc("SetWinEventHook")
	procUnhookWinEvent  = user32.NewProc("UnhookWinEvent")
	procPeekMessage     = user32.NewProc("PeekMessageW")
	procDispatchMessage = user32.NewProc("DispatchMessageW")
	procMsgWait         = user32.NewProc("MsgWaitForMultipleObjectsEx")
	winEventCallback    = syscall.NewCallback(windowEvent)
	observers           sync.Map // OS thread ID -> *windowHelper
)

const (
	eventObjectDestroy        = 0x8001
	eventObjectShow           = 0x8002
	eventObjectLocationChange = 0x800B
	gaRoot                    = 2
	qsAllInput                = 0x04FF
	mwmoInputAvailable        = 0x0004
	pmRemove                  = 1
	wmQuit                    = 0x0012
)

type message struct {
	hwnd           windows.HWND
	id             uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type browserWindows struct {
	mu         sync.Mutex
	helper     *windowHelper
	closed     bool
	mainClosed atomic.Bool
}

// All window state and taskbar operations belong to the hook thread.
type windowHelper struct {
	pid     uint32
	wake    windows.Handle
	request chan windowAction
	result  chan bool
	done    chan struct{}

	main       windows.HWND
	mainClosed *atomic.Bool
	hidden     bool
	taskbar    *taskbarList
	pending    map[windows.HWND]bool
}

type windowAction int

const (
	hide windowAction = iota
	show
	stop
)

// Out-of-context hooks run on the installing thread, even during nested COM
// message loops. Defer window changes until the callback has returned.
func windowEvent(_ uintptr, event uint32, hwnd windows.HWND, object, child int32, _, _ uint32) uintptr {
	if hwnd == 0 || object != 0 || child != 0 {
		return 0
	}
	if value, ok := observers.Load(windows.GetCurrentThreadId()); ok {
		h := value.(*windowHelper)
		if event == eventObjectDestroy {
			if hwnd == h.main {
				// Keep any surviving worker frames off-screen until explicitly shown.
				h.hidden = true
				h.mainClosed.Store(true)
				h.main = 0
			}
			delete(h.pending, hwnd)
		} else {
			h.pending[hwnd] = true
		}
	}
	return 0
}

func (h *windowHelper) loop(ready chan<- bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(h.done)
	h.taskbar = newTaskbarList()
	if h.taskbar != nil {
		defer h.taskbar.release()
	}
	var msg message
	procPeekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, 0)
	thread := windows.GetCurrentThreadId()
	observers.Store(thread, h)
	defer observers.Delete(thread)
	// Chromium owns both the interactive window and worker frames in the
	// browser process. Renderer and utility processes need no hooks.
	for _, events := range [][2]uintptr{{eventObjectDestroy, eventObjectShow}, {eventObjectLocationChange, eventObjectLocationChange}} {
		hook, _, _ := procSetWinEventHook.Call(events[0], events[1], 0, winEventCallback, uintptr(h.pid), 0, 0)
		if hook == 0 {
			ready <- false
			return
		}
		defer procUnhookWinEvent.Call(hook)
	}

	h.scan()
	ready <- true
	for {
		for len(h.pending) > 0 {
			for hwnd := range h.pending {
				delete(h.pending, hwnd)
				h.apply(hwnd)
			}
		}
		result, _, _ := procMsgWait.Call(1, uintptr(unsafe.Pointer(&h.wake)), windows.INFINITE, qsAllInput, mwmoInputAvailable)
		switch result {
		case 0:
			action := <-h.request
			if action == stop {
				return
			}
			h.result <- h.setVisible(action == show)
		case 1:
			if found, _, _ := procPeekMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0, pmRemove); found != 0 {
				if msg.id == wmQuit {
					return
				}
				procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
			}
		default:
			return
		}
	}
}

func (h *windowHelper) scan() {
	for _, hwnd := range topLevelWindows() {
		h.apply(hwnd)
	}
}

func (h *windowHelper) apply(hwnd windows.HWND) {
	if windowProcess(hwnd) != h.pid || !windowVisible(hwnd) {
		return
	}
	root, _, _ := procGetAncestor.Call(uintptr(hwnd), gaRoot)
	if root != uintptr(hwnd) {
		return
	}
	frame := isBrowserFrame(hwnd)
	if h.main == 0 && frame {
		h.main = hwnd
	}
	// Leave menus, address-bar suggestions and other popups untouched while
	// showing the main window. Normal secondary frames are pool workers.
	if !h.hidden && (hwnd == h.main || !frame) {
		return
	}
	moveOffscreen(hwnd)
	if frame && h.taskbar != nil {
		h.taskbar.deleteTab(hwnd)
	}
}

func (h *windowHelper) setVisible(visible bool) bool {
	if h.main == 0 || windowProcess(h.main) != h.pid {
		h.main = 0
		h.scan()
	}
	if h.main == 0 {
		return false
	}
	h.hidden = !visible
	if visible {
		showMainCenter(h.main)
		h.mainClosed.Store(false)
	} else {
		h.scan()
	}
	return true
}

// The caller holds browserWindows.mu. A single auto-reset event wakes the
// message pump for explicit visibility changes and shutdown.
func (h *windowHelper) send(action windowAction) bool {
	select {
	case <-h.done:
		return false
	case h.request <- action:
	}
	windows.SetEvent(h.wake)
	select {
	case result := <-h.result:
		return result
	case <-h.done:
		return false
	}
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
		wake, err := windows.CreateEvent(nil, 0, 0, nil)
		if err != nil {
			return nil
		}
		h := &windowHelper{
			pid:        uint32(b.PID),
			mainClosed: &b.offscreen.mainClosed,
			wake:       wake,
			request:    make(chan windowAction, 1),
			result:     make(chan bool),
			done:       make(chan struct{}),
			pending:    make(map[windows.HWND]bool),
		}
		ready := make(chan bool)
		go h.loop(ready)
		if ok := <-ready; !ok {
			<-h.done
			windows.CloseHandle(wake)
			return nil
		}
		b.offscreen.helper = h
	}
	return b.offscreen.helper
}

func (b *ManagedBrowser) MainClosed() bool {
	return b.offscreen.mainClosed.Load()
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
	return helper != nil && helper.send(hide)
}

func (b *ManagedBrowser) ShowMain() bool {
	b.offscreen.mu.Lock()
	defer b.offscreen.mu.Unlock()
	helper := b.offscreenHelperLocked()
	return helper != nil && helper.send(show)
}

func (b *ManagedBrowser) stopOffscreen() {
	b.offscreen.mu.Lock()
	defer b.offscreen.mu.Unlock()
	b.offscreen.closed = true
	if helper := b.offscreen.helper; helper != nil {
		helper.send(stop)
		windows.CloseHandle(helper.wake)
		b.offscreen.helper = nil
	}
}
