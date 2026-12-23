//go:build windows

package clipboard

import (
	"fmt"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	// openAttempts x openWait is how long to wait for another program that is
	// holding the clipboard open.
	openAttempts = 20
	openWait     = 10 * time.Millisecond
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	openClipboard    = user32.NewProc("OpenClipboard")
	closeClipboard   = user32.NewProc("CloseClipboard")
	emptyClipboard   = user32.NewProc("EmptyClipboard")
	setClipboardData = user32.NewProc("SetClipboardData")

	kernel32      = windows.NewLazySystemDLL("kernel32.dll")
	globalAlloc   = kernel32.NewProc("GlobalAlloc")
	globalFree    = kernel32.NewProc("GlobalFree")
	globalLock    = kernel32.NewProc("GlobalLock")
	globalUnlock  = kernel32.NewProc("GlobalUnlock")
	rtlMoveMemory = kernel32.NewProc("RtlMoveMemory")
)

func copyNative(text string) error {
	// Windows programs expect CRLF line ends, and a NUL would end the text.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.NewReplacer("\n", "\r\n", "\x00", "").Replace(text)
	u16, err := windows.UTF16FromString(text)
	if err != nil {
		return err
	}

	// The clipboard belongs to the thread that opened it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := open(); err != nil {
		return err
	}
	defer closeClipboard.Call()
	if r, _, err := emptyClipboard.Call(); r == 0 {
		return fmt.Errorf("EmptyClipboard: %w", err)
	}

	size := uintptr(len(u16)) * unsafe.Sizeof(u16[0])
	mem, _, err := globalAlloc.Call(gmemMoveable, size)
	if mem == 0 {
		return fmt.Errorf("GlobalAlloc: %w", err)
	}
	ptr, _, err := globalLock.Call(mem)
	if ptr == 0 {
		globalFree.Call(mem)
		return fmt.Errorf("GlobalLock: %w", err)
	}
	rtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u16[0])), size)
	globalUnlock.Call(mem)
	// On success the system owns mem; it must not be freed here.
	if r, _, err := setClipboardData.Call(cfUnicodeText, mem); r == 0 {
		globalFree.Call(mem)
		return fmt.Errorf("SetClipboardData: %w", err)
	}
	return nil
}

func open() error {
	var err error
	for i := 0; i < openAttempts; i++ {
		var r uintptr
		if r, _, err = openClipboard.Call(0); r != 0 {
			return nil
		}
		time.Sleep(openWait)
	}
	return fmt.Errorf("OpenClipboard: %w", err)
}
