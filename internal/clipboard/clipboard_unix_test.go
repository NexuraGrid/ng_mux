//go:build !windows

package clipboard

import (
	"slices"
	"testing"
)

func TestHelper(t *testing.T) {
	cases := []struct {
		name, goos string
		env        map[string]string
		tools      []string
		want       string // program name, "" for none
	}{
		{"mac", "darwin", nil, nil, "pbcopy"},
		{"wayland", "linux", map[string]string{"WAYLAND_DISPLAY": "w", "DISPLAY": ":0"}, []string{"xclip", "wl-copy"}, "wl-copy"},
		{"wayland without wl-copy", "linux", map[string]string{"WAYLAND_DISPLAY": "w", "DISPLAY": ":0"}, []string{"xclip"}, "xclip"},
		{"x11 xsel", "linux", map[string]string{"DISPLAY": ":0"}, []string{"xsel", "wl-copy"}, "xsel"},
		{"no display", "linux", nil, []string{"xclip", "wl-copy"}, ""},
		{"no tools", "linux", map[string]string{"DISPLAY": ":0"}, nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			argv := helper(c.goos, func(k string) string { return c.env[k] },
				func(n string) bool { return slices.Contains(c.tools, n) })
			got := ""
			if len(argv) > 0 {
				got = argv[0]
			}
			if got != c.want {
				t.Fatalf("helper = %q, want %q", got, c.want)
			}
		})
	}
}
