// Package clipboard sets the system clipboard of the machine it runs on.
//
// ngmux also copies with OSC 52, the escape sequence that asks the terminal to
// do it, but many terminals ignore it without a word (GNOME Terminal, the
// Windows console). Setting the clipboard natively from the client, which runs
// on the user's own machine, makes copying work there too. Over SSH the client
// is on the far side, where OSC 52 is the only way back.
package clipboard

import (
	"errors"
	"os"
)

// ErrUnavailable means there is no clipboard here to set: an SSH session, no
// graphical session, or none of the usual clipboard tools installed.
var ErrUnavailable = errors.New("clipboard: no system clipboard available")

// Copy puts text on the system clipboard. It can take a moment (it may run a
// helper program), so call it away from anything the user is waiting on.
func Copy(text string) error {
	if remote(os.Getenv) {
		return ErrUnavailable
	}
	return copyNative(text)
}

// remote reports whether this process runs inside an SSH session, where the
// local clipboard is not the user's.
func remote(getenv func(string) string) bool {
	return getenv("SSH_CONNECTION") != "" || getenv("SSH_CLIENT") != "" || getenv("SSH_TTY") != ""
}
