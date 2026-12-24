package vterm

import (
	"strconv"
	"strings"
	"sync/atomic"
)

// Images reach the real terminal through the kitty graphics protocol. A pane
// cannot place one itself, since only ngmux knows where the pane is, so apps
// use unicode placeholders: they send the image with a virtual placement (U=1)
// and print cells that refer to it (vt10x.Placeholder), which ngmux draws like
// any other text. This file handles the first half: it collects the commands
// to pass on, and keeps them for clients that attach later.
//
// Apps that ask whether images work (a=q) get no answer: a yes makes some, Yazi
// for one, draw at the cursor instead, which would show nothing.

const (
	// maxGraphics bounds the image data kept per pane, in bytes.
	maxGraphics = 32 << 20
	// maxGraphicsCommands bounds how many commands are kept per pane.
	maxGraphicsCommands = 4096
)

// graphicsCmd is one complete command, in as many escape sequences (chunks)
// as the app split it into.
type graphicsCmd struct {
	seq       uint64
	id        uint32
	action    string
	placement string
	chunks    [][]byte
	size      int
}

// graphics is a Term's image state. All but last is guarded by Term.mu.
type graphics struct {
	log   []graphicsCmd // oldest first
	size  int           // bytes in log
	limit int           // maxGraphics, but for tests
	last  atomic.Uint64 // seq of the newest command

	// cur is the command whose chunks are still arriving while loading is
	// set; with drop it is only being skipped.
	cur     graphicsCmd
	loading bool
	drop    bool
}

// Graphics returns the image commands the app sent after mark since (0 for all
// of them) that a terminal still needs, and the mark to pass next time. Each
// chunk is a whole escape sequence and must not be modified; no other graphics
// command may be written between them. Nothing new is a lock-free check, as
// the broadcaster asks on every tick.
func (t *Term) Graphics(since uint64) (chunks [][]byte, last uint64) {
	if last = t.gfx.last.Load(); last == since {
		return nil, last
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, c := range t.gfx.log {
		if c.seq > since {
			chunks = append(chunks, c.chunks...)
		}
	}
	return chunks, t.gfx.last.Load()
}

// onGraphics is vt10x's kitty graphics hook: body is one escape sequence
// without its framing. It runs inside t.t.Write with t.mu held.
func (t *Term) onGraphics(body string) {
	g := &t.gfx
	control, payload, _ := strings.Cut(printable(body), ";")
	keys := make(map[string]string)
	for _, kv := range strings.Split(control, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			keys[k] = v
		}
	}
	action := keys["a"]
	id, _ := strconv.ParseUint(keys["i"], 10, 32)

	switch {
	case g.loading && continues(action) && (id == 0 || uint32(id) == g.cur.id):
		control = "m=" + keys["m"]
		if g.cur.action == "f" {
			control = "a=f," + control
		}
	default: // a new command; an unfinished one is abandoned
		if action == "" {
			action = "t"
		}
		g.cur = graphicsCmd{id: uint32(id), action: action, placement: keys["p"]}
		g.drop = !forwards(action, keys) || id == 0
		control = withoutQuiet(control)
	}

	if !g.drop {
		// Quiet: a terminal's reply would arrive as if the user typed it.
		seq := "\x1b_G" + control + ",q=2"
		if payload != "" {
			seq += ";" + payload
		}
		seq += "\x1b\\"
		g.cur.chunks = append(g.cur.chunks, []byte(seq))
		g.cur.size += len(seq)
		if g.cur.size > g.limit {
			g.drop = true
			g.cur.chunks = nil
		}
	}
	if g.loading = keys["m"] == "1"; g.loading {
		return
	}
	if !g.drop {
		g.add(g.cur)
	}
	g.cur = graphicsCmd{}
}

// continues reports whether a command with this action can be a further chunk
// of the one being sent.
func continues(action string) bool {
	return action == "" || action == "t" || action == "T" || action == "f"
}

// forwards reports whether a command makes sense outside its pane. Showing an
// image at the cursor does not (ngmux moves the real one around), nor does
// deleting by position or everything, which would reach other panes.
func forwards(action string, keys map[string]string) bool {
	switch action {
	case "t", "f", "a", "c": // image data, animation
		return true
	case "T", "p":
		return keys["U"] == "1"
	case "d":
		return keys["d"] == "i" || keys["d"] == "I"
	}
	return false
}

// add appends c to the log, dropping the commands it makes redundant and then
// the oldest ones beyond the limits.
func (g *graphics) add(c graphicsCmd) {
	kept := g.log[:0]
	size := 0
	for _, old := range g.log {
		if !c.replaces(old) {
			kept = append(kept, old)
			size += old.size
		}
	}
	clear(g.log[len(kept):])
	c.seq = g.last.Load() + 1
	g.log = append(kept, c)
	g.size = size + c.size

	n := 0
	for g.size > g.limit || len(g.log)-n > maxGraphicsCommands {
		g.size -= g.log[n].size
		n++
	}
	if n > 0 {
		g.log = append([]graphicsCmd(nil), g.log[n:]...)
	}
	g.last.Store(c.seq)
}

// replaces reports whether a terminal that gets c no longer needs old.
func (c graphicsCmd) replaces(old graphicsCmd) bool {
	if c.id != old.id {
		return false
	}
	places := old.action == "p" || old.action == "d"
	switch c.action {
	case "t", "T": // a new image under the same id
		return true
	case "p":
		return places && c.placement == old.placement
	case "d":
		if c.placement != "" {
			return places && c.placement == old.placement
		}
		// Only "I" frees the image data as well.
		return places || strings.Contains(string(c.chunks[0]), "d=I")
	}
	return false
}

// withoutQuiet removes the q key from a command's control data.
func withoutQuiet(control string) string {
	kept := strings.Split(control, ",")
	n := 0
	for _, kv := range kept {
		if kv != "" && !strings.HasPrefix(kv, "q=") {
			kept[n] = kv
			n++
		}
	}
	return strings.Join(kept[:n], ",")
}

// printable drops everything but printable ASCII, all that a command may hold.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return -1
		}
		return r
	}, s)
}
