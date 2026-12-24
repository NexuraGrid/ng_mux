//go:build !windows

package ptyx

import (
	"math"

	"github.com/aymanbagabas/go-pty"
)

// Resize sets the whole window size: go-pty's own Resize leaves the pixels out.
func (g *goPtyBackend) Resize(cols, rows, xpx, ypx int) error {
	pt, ok := g.pty.(pty.UnixPty)
	if !ok {
		return g.pty.Resize(cols, rows)
	}
	return pt.SetWinsize(&pty.Winsize{
		Col: uint16(cols), Row: uint16(rows),
		Xpixel: uint16(min(xpx, math.MaxUint16)), Ypixel: uint16(min(ypx, math.MaxUint16)),
	})
}
