package server

import "golang.org/x/sys/windows"

var getSystemMetrics = windows.NewLazySystemDLL("user32.dll").NewProc("GetSystemMetrics")

// machineStopping reports whether Windows is shutting down or logging the user
// off. It tells no background process, and ends their shells one by one.
func machineStopping() bool {
	const smShuttingDown = 0x2000
	n, _, _ := getSystemMetrics.Call(smShuttingDown)
	return n != 0
}
