//go:build windows

package clipboard

import (
	"os/exec"
	"strings"
	"testing"
)

func TestCopyRoundTrip(t *testing.T) {
	for _, name := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		t.Setenv(name, "")
	}
	if err := open(); err != nil {
		t.Skipf("no usable clipboard in this session: %v", err)
	}
	closeClipboard.Call()

	if err := Copy("line one\nline two"); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("powershell", "-NoProfile", "-Command", "Get-Clipboard -Raw").Output()
	if err != nil {
		t.Skipf("cannot read the clipboard back: %v", err)
	}
	if got := strings.TrimRight(string(out), "\r\n"); got != "line one\r\nline two" {
		t.Fatalf("clipboard = %q", got)
	}
}
