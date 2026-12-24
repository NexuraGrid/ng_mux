package main

import (
	"fmt"
	"os"
	"strings"
)

// processInfo returns the name and the parent of a process, "" and 0 if it
// cannot tell.
func processInfo(pid int) (name string, parent int) {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", 0
	}
	// "pid (name) state parent ...", and the name may hold anything.
	s := string(b)
	i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if i < 0 || j < i {
		return "", 0
	}
	var state string
	_, _ = fmt.Sscan(s[j+1:], &state, &parent)
	return s[i+1 : j], parent
}
