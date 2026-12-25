package ptyx

import (
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WorkDir is the folder that a process is in, "" if unknown. It is what cmd.exe
// calls its folder, but PowerShell keeps its own and never tells Windows.
func WorkDir(pid int) string {
	if pid <= 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	read := func(at unsafe.Pointer, to unsafe.Pointer, size uintptr) bool {
		var n uintptr
		return windows.ReadProcessMemory(h, uintptr(at), (*byte)(to), size, &n) == nil && n == size
	}
	var info windows.PROCESS_BASIC_INFORMATION
	if windows.NtQueryInformationProcess(h, windows.ProcessBasicInformation, unsafe.Pointer(&info), uint32(unsafe.Sizeof(info)), nil) != nil {
		return ""
	}
	var peb windows.PEB
	if !read(unsafe.Pointer(info.PebBaseAddress), unsafe.Pointer(&peb), unsafe.Sizeof(peb)) {
		return ""
	}
	var params windows.RTL_USER_PROCESS_PARAMETERS
	if !read(unsafe.Pointer(peb.ProcessParameters), unsafe.Pointer(&params), unsafe.Sizeof(params)) {
		return ""
	}
	path := params.CurrentDirectory.DosPath
	if path.Length < 2 {
		return ""
	}
	buf := make([]uint16, path.Length/2)
	if !read(unsafe.Pointer(path.Buffer), unsafe.Pointer(&buf[0]), uintptr(len(buf))*2) {
		return ""
	}
	return filepath.Clean(windows.UTF16ToString(buf))
}
