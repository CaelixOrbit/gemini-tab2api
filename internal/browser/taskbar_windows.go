package browser

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	ole32                = windows.NewLazySystemDLL("ole32.dll")
	procCoInitializeEx   = ole32.NewProc("CoInitializeEx")
	procCoCreateInstance = ole32.NewProc("CoCreateInstance")
	procCoUninitialize   = ole32.NewProc("CoUninitialize")
)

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
	initialized := hr == 0 || hr == 1
	if !initialized && uint32(hr) != rpcChangedMode {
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
