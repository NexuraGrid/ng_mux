//go:build !windows

package server

// machineStopping reports whether the machine is known to be going down. Outside
// Windows the daemon gets a signal for that (see notifyStop).
func machineStopping() bool { return false }
