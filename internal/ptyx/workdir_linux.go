package ptyx

import (
	"os"
	"strconv"
	"strings"
)

// WorkDir is the folder that a process is in, "" if unknown.
func WorkDir(pid int) string {
	if pid <= 0 {
		return ""
	}
	dir, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	if err != nil || strings.HasSuffix(dir, " (deleted)") {
		return ""
	}
	return dir
}
