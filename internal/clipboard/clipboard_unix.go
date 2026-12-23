//go:build !windows

package clipboard

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// helperTimeout bounds a clipboard helper that hangs (an unresponsive display
// server).
const helperTimeout = 3 * time.Second

func copyNative(text string) error {
	argv := helper(runtime.GOOS, os.Getenv, func(name string) bool {
		_, err := exec.LookPath(name)
		return err == nil
	})
	if argv == nil {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(context.Background(), helperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(text)
	if runtime.GOOS == "darwin" {
		cmd.Env = append(os.Environ(), "LC_CTYPE=UTF-8") // else pbcopy mangles non-ASCII
	}
	return cmd.Run()
}

// helper picks the command that sets the clipboard from its stdin, or nil.
func helper(goos string, getenv func(string) string, has func(string) bool) []string {
	if goos == "darwin" {
		return []string{"pbcopy"}
	}
	if getenv("WAYLAND_DISPLAY") != "" && has("wl-copy") {
		return []string{"wl-copy"}
	}
	if getenv("DISPLAY") != "" {
		switch {
		case has("xclip"):
			return []string{"xclip", "-selection", "clipboard", "-in"}
		case has("xsel"):
			return []string{"xsel", "--clipboard", "--input"}
		}
	}
	return nil
}
