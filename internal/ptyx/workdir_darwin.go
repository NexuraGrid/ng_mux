package ptyx

import (
	"bytes"
	"syscall"
	"unsafe"
)

// What proc_pidinfo(pid, PROC_PIDVNODEPATHINFO) of libproc asks the kernel, and
// where its answer (struct proc_vnodepathinfo) has the path of the folder: after
// a struct vnode_info. Releases are built without cgo, so libproc is no option.
const (
	sysProcInfo          = 336
	procInfoCallPidInfo  = 2
	procPidVnodePathInfo = 9
	vnodeInfoSize        = 152
	maxPathLen           = 1024
	vnodePathInfoSize    = 2 * (vnodeInfoSize + maxPathLen)
)

// WorkDir is the folder that a process is in, "" if unknown.
func WorkDir(pid int) string {
	if pid <= 0 {
		return ""
	}
	var buf [vnodePathInfoSize]byte
	n, _, errno := syscall.Syscall6(sysProcInfo, procInfoCallPidInfo, uintptr(pid), procPidVnodePathInfo, 0,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 || int(n) != len(buf) {
		return ""
	}
	path, _, _ := bytes.Cut(buf[vnodeInfoSize:vnodeInfoSize+maxPathLen], []byte{0})
	return string(path)
}
