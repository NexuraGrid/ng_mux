package termio

import "testing"

func TestGraphics(t *testing.T) {
	for _, tt := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{"TERM": "xterm-256color"}, false},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "nxgterm"}, true},
		{map[string]string{"TERM_PROGRAM": "vscode"}, false},
		{map[string]string{"TERM": "xterm-kitty"}, true},
		{map[string]string{"TERM": "xterm-ghostty"}, true},
		{map[string]string{"TERM": "xterm-256color", "NGMUX_GRAPHICS": "1"}, true},
		{map[string]string{"TERM_PROGRAM": "nxgterm", "NGMUX_GRAPHICS": "0"}, false},
	} {
		if got := Graphics(func(k string) string { return tt.env[k] }); got != tt.want {
			t.Errorf("Graphics(%v) = %v, want %v", tt.env, got, tt.want)
		}
	}
}
