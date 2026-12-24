package ptyx

// Resize ignores the size in pixels: ConPTY has no notion of it.
func (g *goPtyBackend) Resize(cols, rows, _, _ int) error { return g.pty.Resize(cols, rows) }
