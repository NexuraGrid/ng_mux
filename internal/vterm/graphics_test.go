package vterm

import (
	"strings"
	"testing"
)

func graphicsText(t *Term, since uint64) string {
	chunks, _ := t.Graphics(since)
	var b strings.Builder
	for _, c := range chunks {
		b.Write(c)
	}
	return b.String()
}

func TestGraphicsForwarding(t *testing.T) {
	st := "\x1b\\"
	tests := []struct{ name, in, want string }{
		{"virtual image", "\x1b_Ga=T,U=1,i=7,f=100;QUJD" + st, "\x1b_Ga=T,U=1,i=7,f=100,q=2;QUJD" + st},
		{"quiet is forced", "\x1b_Gq=1,i=7;QQ==" + st, "\x1b_Gi=7,q=2;QQ==" + st},
		{"chunks", "\x1b_Gi=7,m=1;QUJD" + st + "text\x1b_Gm=0;QQ==" + st,
			"\x1b_Gi=7,m=1,q=2;QUJD" + st + "\x1b_Gm=0,q=2;QQ==" + st},
		{"unfinished chunks wait", "\x1b_Gi=7,m=1;QUJD" + st, ""},
		{"placement of a sent image", "\x1b_Gi=7;QQ==" + st + "\x1b_Ga=p,U=1,i=7,c=4,r=2" + st,
			"\x1b_Gi=7,q=2;QQ==" + st + "\x1b_Ga=p,U=1,i=7,c=4,r=2,q=2" + st},
		{"tmux wrapped", "\x1bPtmux;\x1b\x1b_Ga=T,U=1,i=7;QQ==\x1b\x1b\\" + st, "\x1b_Ga=T,U=1,i=7,q=2;QQ==" + st},
		// These act on the real cursor or on other panes' images.
		{"placed at the cursor", "\x1b_Ga=T,i=7,m=1;QUJD" + st + "\x1b_Gm=0;QQ==" + st, ""},
		{"placement at the cursor", "\x1b_Ga=p,i=7" + st, ""},
		{"delete everything", "\x1b_Ga=d" + st, ""},
		{"no id", "\x1b_Ga=T,U=1;QQ==" + st, ""},
		{"query", "\x1b_Ga=q,i=1;AAAA" + st, ""},
		{"other APC", "\x1b_hello" + st, ""},
		// Only what a terminal still needs is kept for the next one.
		{"sent again", "\x1b_Gi=7;QQ==" + st + "\x1b_Gi=7;Qg==" + st, "\x1b_Gi=7,q=2;Qg==" + st},
		{"deleted", "\x1b_Ga=T,U=1,i=7;QQ==" + st + "\x1b_Ga=d,d=I,i=7" + st, "\x1b_Ga=d,d=I,i=7,q=2" + st},
		{"placed again", "\x1b_Ga=p,U=1,i=7,c=1" + st + "\x1b_Ga=p,U=1,i=7,c=2" + st, "\x1b_Ga=p,U=1,i=7,c=2,q=2" + st},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Byte by byte, as a pty may split it anywhere.
			term := New(20, 2, nil)
			for i := range len(tt.in) {
				term.Write([]byte{tt.in[i]})
			}
			if got := graphicsText(term, 0); got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
			s := term.Snapshot()
			for _, c := range s.Cells {
				if strings.ContainsRune("GQ_=;\\", c.Ch) {
					t.Fatalf("image data leaked on screen: %q", c.Ch)
				}
			}
		})
	}
}

func TestGraphicsSinceReturnsOnlyNewCommands(t *testing.T) {
	term := New(20, 2, nil)
	term.Write([]byte("\x1b_Gi=1;QQ==\x1b\\"))
	_, last := term.Graphics(0)
	if got := graphicsText(term, last); got != "" {
		t.Fatalf("nothing new, got %q", got)
	}
	term.Write([]byte("\x1b_Gi=2;Qg==\x1b\\"))
	if got, want := graphicsText(term, last), "\x1b_Gi=2,q=2;Qg==\x1b\\"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// The images kept for later clients are bounded, oldest out first.
func TestGraphicsMemoryIsBounded(t *testing.T) {
	term := New(20, 2, nil)
	term.gfx.limit = 100
	for _, id := range []string{"1", "2", "3"} {
		term.Write([]byte("\x1b_Gi=" + id + ";" + strings.Repeat("A", 40) + "\x1b\\"))
	}
	got := graphicsText(term, 0)
	if strings.Contains(got, "i=1,") || !strings.Contains(got, "i=3,") || len(got) > 100 {
		t.Fatalf("kept %d bytes: %q", len(got), got)
	}
	term.Write([]byte("\x1b_Gi=4,m=1;" + strings.Repeat("A", 80) + "\x1b\\\x1b_Gm=0;" + strings.Repeat("A", 80) + "\x1b\\"))
	if strings.Contains(graphicsText(term, 0), "i=4") {
		t.Fatal("an image over the limit was kept")
	}
}
