package theme

import (
	"reflect"
	"testing"
)

// colours lists every colour a palette sets, by field name.
func colours(p Palette) map[string]int {
	out := map[string]int{"StatusFG": p.StatusFG, "StatusBG": p.StatusBG}
	v := reflect.ValueOf(p)
	for i := 0; i < v.NumField(); i++ {
		if st, ok := v.Field(i).Interface().(Style); ok {
			name := v.Type().Field(i).Name
			out[name+".FG"], out[name+".BG"] = st.FG, st.BG
		}
	}
	return out
}

// Every theme but modern must render on old terminals: the 8 base colours plus
// bright-black at most, never the 256-colour or truecolour range.
func TestThemesUseOnlyBaseColours(t *testing.T) {
	for _, name := range Names() {
		p, ok := Lookup(name)
		if !ok {
			t.Fatalf("Lookup(%q) failed for a listed name", name)
		}
		limit := 8
		if name == "modern" {
			limit = 255
		}
		for field, c := range colours(p) {
			if c != Default && c != Inherit && (c < 0 || c > limit) {
				t.Errorf("%s.%s = %d, want 0..%d, Default or Inherit", name, field, c, limit)
			}
		}
	}
}

func TestMonoUsesNoColour(t *testing.T) {
	for field, c := range colours(Mono()) {
		if c != Default && c != Inherit {
			t.Errorf("mono %s = %d, want Default or Inherit", field, c)
		}
	}
	m := Mono()
	if m.BorderActive == m.BorderDim {
		t.Error("mono must still tell the focused pane's borders apart")
	}
}

// Light must not put yellow text on the light bar or as an accent.
func TestLightAvoidsYellowText(t *testing.T) {
	for field, c := range colours(Light()) {
		if c == 3 && field[len(field)-2:] == "FG" {
			t.Errorf("light %s is yellow text", field)
		}
	}
}

// Auto only picks the 256-colour theme where the terminal says it has them.
func TestAuto(t *testing.T) {
	for _, c := range []struct{ key, value, want string }{
		{"COLORTERM", "truecolor", "modern"},
		{"COLORTERM", "24bit", "modern"},
		{"TERM", "xterm-256color", "modern"},
		{"WT_SESSION", "some-id", "modern"},
		{"TERM", "xterm", "dark"},
		{"TERM", "linux", "dark"},
		{"NOTHING", "", "dark"},
	} {
		got := Auto(func(k string) string {
			if k == c.key {
				return c.value
			}
			return ""
		})
		if got != c.want {
			t.Errorf("Auto with %s=%s = %q, want %q", c.key, c.value, got, c.want)
		}
	}
}

func TestLookupAndNames(t *testing.T) {
	if got := Names(); !reflect.DeepEqual(got, []string{"dark", "light", "modern", "mono"}) {
		t.Errorf("Names() = %v", got)
	}
	if _, ok := Lookup("solarized"); ok {
		t.Error("Lookup of an unknown theme should fail")
	}
	if p, _ := Lookup(DefaultName); p != Dark() {
		t.Error("the default theme should be dark")
	}
}
