package server

import (
	"encoding/base64"

	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

// osc52MaxInput caps how much text we will try to push to the OS clipboard. The
// OSC 52 sequence is base64 and many terminals reject very long ones, so a
// larger one only goes to the client's native clipboard and the paste buffer.
const osc52MaxInput = 74994 / 4 * 3

// maxClipboardText caps the text sent for the native clipboard, well within the
// protocol's frame limit even when JSON has to escape it.
const maxClipboardText = 1 << 20

// clipboardMessage asks a client to put text on the clipboard. ok is false when
// there is nothing to send or it is too large.
func clipboardMessage(text string) (m protocol.Message, ok bool) {
	if seq := osc52(text); seq != nil {
		return protocol.Message{Type: protocol.TypeSetClipboard, Data: seq}, true
	}
	if text == "" || len(text) > maxClipboardText {
		return protocol.Message{}, false
	}
	return protocol.Message{Type: protocol.TypeSetClipboard, Name: text}, true
}

// osc52 wraps text in an OSC 52 "set clipboard" sequence: ESC ] 52 ; c ; <b64> BEL.
// It returns nil when text is empty or too large to encode safely.
func osc52(text string) []byte {
	if text == "" || len(text) > osc52MaxInput {
		return nil
	}
	enc := base64.StdEncoding.EncodeToString([]byte(text))
	out := make([]byte, 0, len(enc)+8)
	out = append(out, "\x1b]52;c;"...)
	out = append(out, enc...)
	out = append(out, '\a')
	return out
}
