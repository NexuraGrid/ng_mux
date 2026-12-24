package termio

import "strings"

// Graphics reports whether the terminal shows images sent with the kitty
// graphics protocol and placed with unicode placeholders, going by the
// environment. NGMUX_GRAPHICS=1 or 0 decides it instead, e.g. over SSH, where
// TERM_PROGRAM does not arrive.
func Graphics(getenv func(string) string) bool {
	switch getenv("NGMUX_GRAPHICS") {
	case "1":
		return true
	case "0":
		return false
	}
	switch strings.ToLower(getenv("TERM_PROGRAM")) {
	case "nxgterm", "ghostty", "kitty":
		return true
	}
	term := getenv("TERM")
	return getenv("KITTY_WINDOW_ID") != "" || strings.Contains(term, "kitty") || strings.Contains(term, "ghostty")
}
