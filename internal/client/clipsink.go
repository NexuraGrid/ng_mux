package client

import (
	"bytes"
	"encoding/base64"

	"github.com/MauricioJC3/ng_mux/internal/clipboard"
	"github.com/MauricioJC3/ng_mux/internal/protocol"
)

// clipSink copies text to the system clipboard from a goroutine of its own, so
// a slow clipboard never delays the screen. Only the newest text matters: one
// still waiting when another arrives is dropped.
type clipSink struct {
	next chan string
	copy func(string) error
}

func newClipSink() *clipSink {
	return &clipSink{next: make(chan string, 1), copy: clipboard.Copy}
}

// run copies until stop is closed. A failure needs no report: the OSC 52
// sequence sent alongside may well have done the job.
func (c *clipSink) run(stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case text := <-c.next:
			_ = c.copy(text)
		}
	}
}

// offer queues text, replacing one still waiting. Only one goroutine may call it.
func (c *clipSink) offer(text string) {
	if text == "" {
		return
	}
	select {
	case <-c.next:
	default:
	}
	c.next <- text
}

// clipboardText is the text a TypeSetClipboard message carries: in Name when it
// was too long for OSC 52, else inside the OSC 52 sequence in Data.
func clipboardText(m protocol.Message) string {
	if m.Name != "" {
		return m.Name
	}
	b64, ok := bytes.CutPrefix(m.Data, []byte("\x1b]52;c;"))
	if !ok {
		return ""
	}
	text, err := base64.StdEncoding.DecodeString(string(bytes.TrimSuffix(b64, []byte("\a"))))
	if err != nil {
		return ""
	}
	return string(text)
}
