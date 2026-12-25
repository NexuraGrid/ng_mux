package render

import (
	"strings"
	"testing"

	"github.com/MauricioJC3/ng_mux/internal/vterm"
)

// lines is what a view shows, blanks at the end of lines and below left out.
func lines(view *vterm.Frozen) string {
	var out []string
	for i := range view.Lines() {
		var b strings.Builder
		for _, c := range view.Line(i) {
			if c.Width != 0 {
				b.WriteRune(max(c.Ch, ' '))
			}
		}
		out = append(out, strings.TrimRight(b.String(), " "))
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func TestTextShowsTheSameAgain(t *testing.T) {
	src := vterm.New(10, 4, nil)
	src.Write([]byte("one\r\ntwo\r\n\r\n\x1b[1;31mred\x1b[0m x\r\nabcdefghijKLM\r\n日本e\u0301\r\n\x1b[44m  \x1b[0m\r\n$ "))
	view := src.Freeze()
	text := Text(view, 100)

	dst := vterm.New(10, 4, nil)
	dst.Write(text)
	got := dst.Freeze()
	if lines(got) != lines(view) {
		t.Fatalf("got\n%s\nwant\n%s", lines(got), lines(view))
	}
	if again := Text(got, 100); string(again) != string(text) {
		t.Errorf("saved again it changes:\n%q\n%q", text, again)
	}
	if !strings.Contains(string(text), "abcdefghijKLM") {
		t.Errorf("a wrapped line was broken in two: %q", text)
	}
	if !strings.Contains(string(text), "\x1b[0;1;38;5;1;49mred") && !strings.Contains(string(text), "\x1b[0;1;31;49mred") {
		t.Errorf("colours are lost: %q", text)
	}
	if !strings.Contains(string(text), "日本e\u0301") {
		t.Errorf("wide characters or marks are lost: %q", text)
	}
}

func TestTextLimitAndBlank(t *testing.T) {
	term := vterm.New(10, 3, nil)
	if got := string(Text(term.Freeze(), 5)); got != "\x1b[0m" {
		t.Errorf("an empty pane gives %q", got)
	}
	term.Write([]byte("1\r\n2\r\n3\r\n4\r\n5"))
	if got := string(Text(term.Freeze(), 2)); got != "4\r\n5\r\n\x1b[0m" {
		t.Errorf("the last two lines are %q", got)
	}
}
