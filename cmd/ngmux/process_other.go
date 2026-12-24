//go:build !linux

package main

// processInfo returns the name and the parent of a process. Only Linux has a
// cheap way that needs no other program, which a hook has no time for.
func processInfo(int) (name string, parent int) { return "", 0 }
