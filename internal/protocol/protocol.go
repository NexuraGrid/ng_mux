// Package protocol defines the wire format between the ngmux client and server.
//
// Frames are length-prefixed JSON: a 4-byte big-endian uint32 length header
// followed by that many bytes of JSON-encoded Message. This is deliberately
// simple and portable; it works identically over Unix sockets and Windows
// named pipes.
package protocol

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// Type identifies the kind of a Message.
type Type string

const (
	// Client -> server.
	TypeAttach      Type = "attach"       // client asks to attach; Name = session, Cols/Rows = size, Graphics
	TypeInput       Type = "input"        // raw keystrokes for the active pane; carries Data
	TypeResize      Type = "resize"       // client terminal resized; carries Cols/Rows
	TypeCommand     Type = "command"      // a fixed multiplexer command; carries Name (and maybe N)
	TypeExec        Type = "exec"         // a free-form command line; carries Name
	TypeMouse       Type = "mouse"        // a mouse event; MX/MY = cell, MB = button, Name = kind
	TypeRefresh     Type = "refresh"      // ask the server for a full repaint
	TypeListReq     Type = "list_req"     // request the session list
	TypeKillServer  Type = "kill_server"  // shut the server down
	TypeKillSession Type = "kill_session" // kill one session; carries Name
	TypePassthrough Type = "passthrough"  // client passthrough mode changed; N = 1 on, 0 off

	// Server -> client.
	TypeFrame        Type = "frame"         // pre-rendered ANSI screen update; carries Data
	TypeGraphics     Type = "graphics"      // kitty graphics sequences to emit; only for clients that attached with Graphics
	TypeListReply    Type = "list_reply"    // carries Sessions
	TypeExecReply    Type = "exec_reply"    // result of a TypeExec; Name = output text
	TypeError        Type = "error"         // carries Name (message text)
	TypeBye          Type = "bye"           // server is detaching or closing this client; Name says why
	TypeSetClipboard Type = "set_clipboard" // Data is an OSC 52 sequence for the client to emit; when the text is too long for one, Name holds it as is
)

// Mouse event kinds carried in a TypeMouse message's Name.
const (
	MousePress     = "press"
	MouseRelease   = "release"
	MouseDrag      = "drag"
	MouseWheelUp   = "wheel-up"
	MouseWheelDown = "wheel-down"
)

// Command names carried by a TypeCommand message.
const (
	CmdSplitHorizontal = "split-horizontal" // new pane to the right
	CmdSplitVertical   = "split-vertical"   // new pane below
	CmdFocusNext       = "focus-next"
	CmdFocusPrev       = "focus-prev"
	CmdKillPane        = "kill-pane"
	CmdDetach          = "detach"

	// Pane resize; the direction is the edge the active pane's boundary moves.
	CmdResizeLeft  = "resize-left"
	CmdResizeRight = "resize-right"
	CmdResizeUp    = "resize-up"
	CmdResizeDown  = "resize-down"

	// Windows (within the client's current session).
	CmdNewWindow    = "new-window"
	CmdNextWindow   = "next-window"
	CmdPrevWindow   = "prev-window"
	CmdSelectWindow = "select-window" // target index carried in Message.N
	CmdKillWindow   = "kill-window"

	// Sessions (changes which session this client views).
	CmdNextSession = "next-session"
	CmdPrevSession = "prev-session"

	// Copy-mode / paste buffer.
	CmdCopyMode = "copy-mode" // enter scrollback / selection mode on the active pane
	CmdPaste    = "paste"     // write the paste buffer into the active pane
)

// SessionInfo is a single row in a list reply.
type SessionInfo struct {
	Name     string `json:"name"`
	Windows  int    `json:"windows"`
	Panes    int    `json:"panes"`
	Attached bool   `json:"attached"`
}

// AgentInfo is one coding agent in the reply to `agent list --json`.
type AgentInfo struct {
	Pane       uint64 `json:"pane"` // the pane's NGMUX_PANE
	Name       string `json:"name"`
	Kind       string `json:"kind,omitempty"`
	Account    string `json:"account,omitempty"`
	Role       string `json:"role,omitempty"`
	Dir        string `json:"dir,omitempty"` // the folder it works in, if known
	State      string `json:"state"`
	Since      int64  `json:"since"`               // Unix seconds the state last changed
	Usage      *int   `json:"usage,omitempty"`     // percent of the quota used, if known
	ResetsAt   int64  `json:"resets_at,omitempty"` // Unix seconds the quota resets, if known
	Session    string `json:"session"`
	Window     int    `json:"window"`
	WindowName string `json:"window_name"`
	Index      int    `json:"index"`             // position of the pane in its window
	Accepts    bool   `json:"accepts_tasks"`     // the user lets other agents give it work
	Waiting    int    `json:"waiting,omitempty"` // tasks it has not got yet
	Task       int    `json:"task,omitempty"`    // the one it works on
}

// AgentPlaces is the reply to `agent places --json`: what a form to start an
// agent offers.
type AgentPlaces struct {
	Dirs    []string `json:"dirs"`          // where panes are, the one the user looks at first
	Accepts bool     `json:"accepts_tasks"` // new agents take work from others
}

// TaskInfo is what one agent asked another, in the reply to `agent tasks --json`
// and `agent task ID --json`.
type TaskInfo struct {
	ID      int    `json:"id"`
	From    string `json:"from"` // "-" for the command line
	To      string `json:"to"`
	Message bool   `json:"message,omitempty"` // it expects no answer
	State   string `json:"state"`
	Since   int64  `json:"since"` // Unix seconds the state last changed
	Text    string `json:"text"`
	Answer  string `json:"answer,omitempty"` // or why there is none
	Over    bool   `json:"over"`
}

// TasksText says what the agent has to do with tasks: "#3", "on", "2 waiting".
func (a AgentInfo) TasksText() string {
	var parts []string
	if a.Task != 0 {
		parts = append(parts, fmt.Sprintf("#%d", a.Task))
	} else if a.Accepts {
		parts = append(parts, "on")
	}
	if a.Waiting > 0 {
		parts = append(parts, fmt.Sprintf("%d waiting", a.Waiting))
	}
	return strings.Join(parts, ", ")
}

// Age is how long the agent has been in its state, as "42s", "5m" or "3h".
func (a AgentInfo) Age(now time.Time) string { return Age(a.Since, now) }

// Age is the time from since, in Unix seconds, until now.
func Age(since int64, now time.Time) string {
	switch s := max(now.Unix()-since, 0); {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm", s/60)
	default:
		return fmt.Sprintf("%dh", s/3600)
	}
}

// UsageText is the quota used, as "72%", or "?" if unknown.
func (a AgentInfo) UsageText() string {
	if a.Usage == nil {
		return "?"
	}
	return fmt.Sprintf("%d%%", *a.Usage)
}

// Message is the single envelope exchanged in both directions. Unused fields
// are omitted from the JSON encoding.
type Message struct {
	Type     Type          `json:"t"`
	Cols     int           `json:"cols,omitempty"`
	Rows     int           `json:"rows,omitempty"`
	N        int           `json:"n,omitempty"`   // command argument (e.g. select-window index)
	XPixel   int           `json:"xpx,omitempty"` // with Cols/Rows: the size in pixels, if known
	YPixel   int           `json:"ypx,omitempty"`
	MX       int           `json:"mx,omitempty"`
	MY       int           `json:"my,omitempty"`
	MB       int           `json:"mb,omitempty"`
	Data     []byte        `json:"data,omitempty"`
	Name     string        `json:"name,omitempty"`
	Sessions []SessionInfo `json:"sessions,omitempty"`
	Graphics bool          `json:"graphics,omitempty"` // attach: the terminal shows kitty images
}

// maxFrame bounds a single message so a corrupt or hostile length header
// cannot make the reader allocate without limit.
const maxFrame = 8 << 20 // 8 MiB

// Conn wraps a byte stream with message framing. Write is safe to call
// concurrently from multiple goroutines: each call serializes header and
// payload into one buffer under a lock and issues a single underlying
// Write, so two callers can never interleave a header from one message
// with the payload of another. Read is not safe for concurrent use — the
// wire is a single ordered stream, so a Conn must have at most one reader
// goroutine at a time.
type Conn struct {
	rwc io.ReadWriteCloser

	writeMu  sync.Mutex
	writeBuf []byte // scratch buffer reused across Write calls, guarded by writeMu
}

// NewConn wraps rwc with message framing.
func NewConn(rwc io.ReadWriteCloser) *Conn {
	return &Conn{rwc: rwc}
}

// Write encodes and sends a single message. Safe for concurrent use; see
// the Conn doc comment.
func (c *Conn) Write(m Message) error {
	payload, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("protocol: marshal: %w", err)
	}
	if len(payload) > maxFrame {
		return fmt.Errorf("protocol: message too large (%d bytes)", len(payload))
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	need := 4 + len(payload)
	if cap(c.writeBuf) < need {
		c.writeBuf = make([]byte, need)
	}
	buf := c.writeBuf[:need]
	binary.BigEndian.PutUint32(buf[:4], uint32(len(payload)))
	copy(buf[4:], payload)

	_, err = c.rwc.Write(buf)
	return err
}

// Read blocks for the next message. Not safe for concurrent use: callers
// that need to read from multiple goroutines must serialize through a
// single reader.
func (c *Conn) Read() (Message, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(c.rwc, hdr[:]); err != nil {
		return Message{}, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > maxFrame {
		return Message{}, fmt.Errorf("protocol: incoming frame too large (%d bytes)", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(c.rwc, buf); err != nil {
		return Message{}, err
	}
	var m Message
	if err := json.Unmarshal(buf, &m); err != nil {
		return Message{}, fmt.Errorf("protocol: unmarshal: %w", err)
	}
	return m, nil
}

// Close closes the underlying stream.
func (c *Conn) Close() error { return c.rwc.Close() }
