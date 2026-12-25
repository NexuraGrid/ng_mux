//go:build !linux && !darwin && !windows

package ptyx

// WorkDir is the folder that a process is in, "" if unknown.
func WorkDir(pid int) string { return "" }
