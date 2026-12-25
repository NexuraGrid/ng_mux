package vterm

import (
	"os"
	"testing"
)

func TestWorkDir(t *testing.T) {
	host, _ := os.Hostname()
	for _, c := range []struct{ out, want string }{
		{"hello", ""},
		{"\x1b]7;file:///home/u/a%20b\x07", "/home/u/a b"},
		{"\x1b]7;file://" + host + "/src;x\x1b\\", "/src;x"},
		{"\x1b]7;file:///C:/src\x07", "C:/src"},
		{"\x1b]9;9;\"C:\\my src\"\x07", `C:\my src`},
		{"\x1b]7;file:///here\x07\x1b]7;file://another-host/there\x07", "/here"},
		{"\x1b]9;9;\\\\host\\share\x07\x1b]9;9;//host/share\x07\x1b]9;9;/\\host\\share\x07", ""},
		{"\x1b]7;file:////host/share\x07\x1b]9;9;\\??\\UNC\\host\x07\x1b]9;9;src\x07", ""},
		{"\x1b]7;http://x/y\x07\x1b]9;4;1;50\x07\x1b]9;a message\x07", ""},
	} {
		term := New(80, 5, nil)
		term.Write([]byte(c.out))
		if got := term.WorkDir(); got != c.want {
			t.Errorf("%q: %q, want %q", c.out, got, c.want)
		}
	}
}
