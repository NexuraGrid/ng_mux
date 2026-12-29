# ngmux

A small, cross-platform terminal multiplexer written in pure Go. Runs on Linux,
macOS and Windows from the same codebase.

On Windows it uses **ConPTY** where available (Windows 10 1809+ / Server 2019+).
Older builds (Windows Server 2016 and earlier) have no ConPTY, so ngmux falls
back to **winpty**: its native helpers are embedded in the executable and
unpacked to `%LOCALAPPDATA%\ngmux\` on first run — nothing extra to install.

Like tmux, it is **client/server**: a background daemon owns every session,
pane, pseudo-terminal and terminal emulator; thin client processes attach to it,
forward keystrokes, and paint the ANSI frames the daemon streams back. Detaching
just kills the client — the daemon and your shells keep running.

## Status: Phase 4

Working now:

- **coding agents**: see which Claude Code or Codex is working and which one
  waits for you, jump to it, start more of them in any project or in a copy of
  the same one, and let them give each other tasks (see
  [Coding agents](#coding-agents))
- background daemon, auto-spawned on first `ngmux`
- **multiple sessions**, each with **multiple windows**, each a tree of panes
  (`ngmux new -s NAME`, `Ctrl-b : new-session -s NAME`, `Ctrl-b m` for the
  session cheat-sheet)
- split a pane left/right or top/bottom; **resize panes** with the keyboard
- move focus between panes; cycle / select / kill windows
- switch between sessions while attached
- sessions **come back after a reboot or a power cut**, with their text, folders
  and Claude Code / Codex conversations ([details](#after-a-restart))
- named sessions: `ngmux new -s work`, `ngmux attach -t work`
- **scrollback + copy-mode**: scroll history, select text, yank to a paste
  buffer, paste it back, and to the system clipboard (`set set-clipboard off`
  to opt out). The view is frozen while you read, however much a worker prints
- **zoom** a pane full-screen (`Ctrl-b z`), **flash pane numbers** (`Ctrl-b q`),
  **swap** / **break** / **join** panes (`Ctrl-b {` `}` `!`, `join-pane -s N`)
- **bracketed paste**: pastes from your terminal reach the pane as text, never
  as ngmux keys (a `Ctrl-b` inside a paste does nothing), and apps that ask for
  bracketed paste (shells, vim, Claude Code) get the paste markers, so a
  multi-line paste is not run line by line. `Ctrl-b ]` pastes the same way
- **text styles and cursor shape as the app sent them**: bold, dim, italic,
  underline, reverse, hidden and strikethrough, with the app's own colors, and
  the cursor shape it picks (block, underline, bar); detaching restores your
  terminal's default cursor
- **double-width characters** (CJK, emoji) render across two columns in panes and the status bar
- **images** from apps that use kitty unicode placeholders, in terminals that
  show them (nxgterm, kitty, Ghostty). Images an app draws at the cursor instead
  are not shown, and apps that ask whether images work get no answer, so some
  must be told: `TERM_PROGRAM=ghostty yazi`. ngmux recognizes the terminal by
  its environment; where that does not arrive (SSH), start it with
  `NGMUX_GRAPHICS=1` (`0` turns images off). Images need an ngmux **server** on
  0.12.0 or later: with an older one, the Yazi command above garbles its whole
  screen (see [Install](#install) for how to update). From the release after
  0.19.0, nxgterm's tools profile sets `TERM_PROGRAM` for Yazi on Linux and macOS
- **combining marks** (accents, emoji variation selectors) stay on their character
- **config file** (`~/.config/ngmux/ngmux.conf`): custom prefix key, key
  bindings, history limit, default shell, status-bar colours
- **command layer**: `ngmux <command> [args]` scripts the running server
  (`new-window`, `split-window -h`, `send-keys`, `select-layout`, `rename-*`, …),
  and `Ctrl-b :` opens the same commands as an in-terminal prompt
- **preset layouts**: `select-layout even-horizontal | even-vertical | tiled |
  main-vertical | main-horizontal`
- **rename** windows and sessions (`Ctrl-b ,` / `Ctrl-b $`)
- **nested tmux**: `Ctrl-b Ctrl-b` sends a literal prefix, `F12` toggles a
  passthrough mode that sends every key to the pane
- **asks before closing** a pane or window with the default keys
- **mouse** (on by default; `set mouse off` to disable): click a pane to focus
  it, drag inside a pane to select and copy its text (only that pane's text,
  straight to the clipboard and the paste buffer), double-click for a word,
  triple-click for a line, `Alt`+drag over apps that use the mouse, drag a border to
  resize, wheel to scroll history, click a window name or the `[+]` button in
  the status bar. Apps that ask for the mouse (vim, htop, …) get the drag
  instead; hold Shift for your terminal's own selection there
- status bar: session name, window list with the active marker, clock
- kill a pane; detach and re-attach
- `ngmux ls`, `ngmux kill-session -t name`, `ngmux kill-server`
- cross-platform PTY (real pty on Unix; ConPTY or embedded winpty on Windows)
  and IPC (Unix socket / named pipe)

Deliberately out of scope: hooks, session groups, `choose-tree`.

### Scrollback caveat

vt10x keeps no history of its own, so ngmux reconstructs scrollback by feeding
the emulator line by line and detecting when the screen scrolls. This is
reliable for shell output; capture is skipped entirely while a full-screen app
(vim, less, htop) holds the alternate screen, matching tmux.

## Install

**Linux / macOS** — one line, no toolchain needed:

```sh
curl -fsSL https://raw.githubusercontent.com/NexuraGrid/ng_mux/main/install.sh | sh
```

It drops the `ngmux` binary in `~/.local/bin` (override with `NGMUX_INSTALL_DIR`)
and adds that directory to your shell's `PATH` if it is missing.

**Windows** — from any shell (cmd, PowerShell, Nushell, Git Bash):

```powershell
powershell -c "irm https://raw.githubusercontent.com/NexuraGrid/ng_mux/main/install.ps1 | iex"
```

Already in a PowerShell prompt? `irm …/install.ps1 | iex` on its own works too.
Prefer a package? `go install github.com/MauricioJC3/ng_mux/cmd/ngmux@latest`
(needs Go 1.27+) drops `ngmux.exe` in `~\go\bin`.

**Update** to the latest release at any time:

```sh
ngmux update
```

This replaces the program, but a server that is already running stays on the
old version. Run `ngmux kill-server` and start ngmux again to finish the
update. That **ends the programs in the panes**, so save your work first; the
sessions themselves [come back](#after-a-restart), unless the server that runs is
of a version from before that. `ngmux version` prints the installed version, not the running server's.

### Using Claude Code or Codex?

Installing or updating ngmux does not touch your agents' settings. Connect each
one once:

```sh
ngmux agent install claude   # shows the change and asks first
ngmux agent install codex    # then open codex and trust the hooks with /hooks
```

Then press `Ctrl-b a` to see them all, and `n` there to start one. To let one
take work from the others, press `t` on it there. More in
[Coding agents](#coding-agents).

### Build from source

```sh
go install github.com/MauricioJC3/ng_mux/cmd/ngmux@latest   # needs Go 1.27+
# or, from a clone:
go build -o ngmux ./cmd/ngmux       # native
GOOS=windows go build ./cmd/ngmux   # Windows binary
```

## Use

```
ngmux [new] [-s name]      start the server if needed, then attach
ngmux attach | a [-t name] attach to a running server, or to saved sessions
ngmux ls                   list sessions
ngmux kill-session -t name kill one session
ngmux kill-server          stop the server; its sessions come back next time
ngmux update               install the latest release
ngmux version              print the installed version
ngmux <command> [args]     run a command on the running server:
  ngmux new-window
  ngmux split-window -h
  ngmux send-keys -t work "make test" Enter
  ngmux select-layout tiled
  ngmux rename-window build
  ngmux rename-session prod
  ngmux list-windows
```

Targets: `-t <session>`, `-t <session>:<window>`, `-t <session>:<window>.<pane>`
(pane and window are indices). `send-keys` arguments are key names (`Enter`,
`Space`, `C-c`, `Up`, …) or literal strings.

### Sessions

A session is a workspace that outlives the client. Detach and its shells (and
whatever they are running) keep going in the daemon; re-attach later, from
anywhere.

```
ngmux new -s work            create "work" and attach
ngmux new -s logs            create a second session
ngmux ls                     list them: name, windows, panes, (attached)
ngmux attach -t work         jump back into one
ngmux kill-session -t logs   stop one session and its shells
```

While attached: `Ctrl-b (` / `Ctrl-b )` move between sessions, `Ctrl-b :
new-session -s NAME` creates one without leaving, `Ctrl-b $` asks for a new name
for the current one, `Ctrl-b d` detaches, and `Ctrl-b m` pops up this list.
An unnamed session gets the next free number (`0`, `1`, `2`, …), like tmux.

### After a restart

If the machine reboots, loses power or ngmux is killed, start ngmux as usual and
your sessions are there again: windows, splits, names and sizes, each pane in the
folder it was in, with the text it showed (its last 2000 lines).

- **Claude Code and Codex** open the conversation they had. Nothing is sent to
  them: a turn that was cut short waits for you to go on. Needs the hooks (see
  [Coding agents](#coding-agents)). Options you had started them with, such as
  `--model`, are not kept.
- **Other programs are not started again.** The text shows what ran, and below it
  there is a new shell.
- **What you close stays closed**: a pane, a window, a session or
  `ngmux kill-session`. `ngmux kill-server` does not count as closing.
- A power cut can lose the last seconds: layout is saved every 2 seconds and text
  every 10, when they change.
- On Windows the old text is above the new prompt: scroll up. The folder is taken
  from the usual `PS C:\src>` prompt; if you changed yours, have it print
  `` "$([char]27)]9;9;$PWD$([char]7)" `` as well, as for Windows Terminal.

The text of your panes is on the disk, in `~/.local/state/ngmux`
(`$XDG_STATE_HOME/ngmux` if set, `%LOCALAPPDATA%\ngmux` on Windows), and can hold
secrets that were on screen. Only your user can read it. `set restore-text off`
leaves the text out, and `set restore-sessions off` turns all of this off; both
delete what was saved when the server next starts. What could not be brought back
is kept in a folder that ends in `.bad`, next to the others, until that happens
again; the log says so. Delete it if you do not need it.

### Key bindings

Prefix is **Ctrl-b** (same as tmux).

| Keys            | Action                     |
|-----------------|----------------------------|
| `Ctrl-b "`      | split top / bottom         |
| `Ctrl-b %`      | split left / right         |
| `Ctrl-b o`      | focus next pane            |
| `Ctrl-b ;`      | focus previous pane        |
| `Ctrl-b →/↓/←/↑`| focus next / previous pane |
| `Ctrl-b H/J/K/L`| resize pane left/down/up/right |
| `Ctrl-b z`      | zoom focused pane (toggle full screen) |
| `Ctrl-b q`      | flash each pane's index    |
| `Ctrl-b {` / `}`| swap focused pane with previous / next |
| `Ctrl-b !`      | break focused pane into its own window |
| `Ctrl-b x`      | kill focused pane (asks first) |
| `Ctrl-b c`      | new window                 |
| `Ctrl-b ,`      | rename window (asks for the name) |
| `Ctrl-b n` / `p`| next / previous window     |
| `Ctrl-b 0`–`9`  | select window by index     |
| `Ctrl-b &`      | kill window (asks first)   |
| `Ctrl-b $`      | rename session (asks for the name) |
| `Ctrl-b (` / `)`| previous / next session    |
| `Ctrl-b m`      | session cheat-sheet (new / attach / list) |
| `Ctrl-b a`      | coding agents: state, jump to one, start one with `n` (see [Coding agents](#coding-agents)) |
| `Ctrl-b [`      | enter copy-mode (scrollback) |
| `Ctrl-b ]`      | paste the paste buffer     |
| `Ctrl-b :`      | command prompt             |
| `Ctrl-b d`      | detach                     |
| `Ctrl-b Ctrl-b` | send a literal Ctrl-b      |
| `F12`           | passthrough mode on / off (no prefix needed) |

### Nested multiplexers (tmux or ngmux inside a pane)

Running tmux (or another ngmux) inside an ngmux pane, both want `Ctrl-b`. Two
ways to reach the inner one:

- `Ctrl-b Ctrl-b` sends one literal `Ctrl-b` to the pane, so `Ctrl-b Ctrl-b c`
  is the inner multiplexer's `Ctrl-b c`.
- `F12` turns on **passthrough**: every key, the prefix included, goes straight
  to the pane, and the status bar shows a `PASSTHROUGH · F12` pill. Press `F12`
  again to get the outer ngmux back. The mode belongs to your client only; other
  clients attached to the same session are unaffected. To put it on a prefix key
  as well, add `bind P passthrough` to the config (or type `Ctrl-b :
  passthrough`).

Alternatively give the outer ngmux a different prefix (`set prefix C-a`).

### Reading logs

Scroll back with the wheel, or with `Ctrl-b [` (copy-mode). Either way the pane
shows a frozen picture of its history: the program keeps running and printing,
but the lines you are reading stay put, even once `history-limit` has dropped
them.

- **After the wheel**: `PageUp` / `PageDown` scroll too; `Esc`, `q` or scrolling
  to the bottom go back to the live screen. Any other key does the same and
  reaches the program, as in a plain terminal.
- **In copy-mode**: arrows / `PageUp` / `PageDown` / `Home` / `End` move and
  scroll, `g` / `G` jump to the oldest / newest line, `Space` starts a
  selection, `Enter`, `y` or `Ctrl-C` copies it and exits, `Esc` or `q` exits.

### Copying text

With the mouse on, releasing a selection copies it; the status bar confirms it.

| To copy | Do this |
|---------|---------|
| from a shell, `nano`, `less`, a worker's logs | drag over the text |
| a word / a line | double-click / triple-click |
| from an app that uses the mouse (`nvim`, `micro`, `htop`) | `Alt`+drag, or `Ctrl-b [` and then drag |

The selection stays highlighted until the next key or click. While it is,
`Ctrl-C` copies it again instead of interrupting the program, and `Esc` only
dismisses it; anything else you type reaches the program. A selection never
crosses the pane's border, and a line the terminal wrapped is copied as one.

Copied text goes to the paste buffer (`Ctrl-b ]`) and the system clipboard: with
the native one of the machine you are sitting at (Windows, macOS, or `wl-copy` /
`xclip` / `xsel` on Linux) and with OSC 52. Over SSH only OSC 52 can reach your
machine, so your terminal has to support it.

An editor's own copy command (`Ctrl-C` in `micro`, `"+y` in `nvim`) uses the
clipboard of the machine the editor runs on. If that is a server, `Alt`+drag is
the simple way out. To have nvim (0.10+) copy with OSC 52 instead:

```lua
local osc52 = require("vim.ui.clipboard.osc52")
local function paste() return { vim.fn.getreg('"', 1, true), vim.fn.getregtype('"') } end
vim.g.clipboard = {
  name = "osc52 copy",
  copy = { ["+"] = osc52.copy("+"), ["*"] = osc52.copy("*") },
  paste = { ["+"] = paste, ["*"] = paste },
}
```

Use that rather than `vim.g.clipboard = "osc52"`: ngmux never lets a program
read your clipboard, so nvim would wait for an answer on every paste. micro's
`"clipboard": "terminal"` copies too, but its own paste then does nothing: paste
with your terminal's shortcut.

To pull a pane back in from another window, `Ctrl-b : join-pane -s N` (add `-h`
for a left/right split); it is the inverse of `Ctrl-b !`.

### Coding agents

Run Claude Code or Codex in several panes and see from anywhere which one is
working and which one waits for you. Install the hooks once per agent:

```sh
ngmux agent install claude   # shows the change and asks first
ngmux agent install codex    # then open codex and trust them with /hooks
```

The installer and `ngmux update` remind you of these commands when they find an
agent that is not connected yet.

Sessions of that agent started afterwards inside a pane show up by themselves.
The tab of a window carries the most urgent state of its agents:

| Mark | State | Meaning |
|------|-------|---------|
| `!`  | blocked | waits for you: a permission or a question. A hidden window also takes the alert colour |
| `%`  | limited | out of quota |
| `*`  | working | a turn is running |
| `-`  | idle | the turn is over |
| `?`  | unknown | registered, nothing heard yet |

`Ctrl-b a` lists the agents of every session, grouped by the folder they work in:
arrows or `j` / `k` and `Enter`, or the number, go to its pane. `s` sends a task
to the selected agent: type it and press `Enter`. It is your own task, so the
agent gets it when its turn ends even if it takes none from other agents. `t`
allows or stops tasks from other agents. From a shell or a script:

```sh
ngmux agent list                  # add --json for a script
ngmux agent read claude           # the last lines of its pane
ngmux agent read claude --last    # its answer at the end of its last turn
ngmux agent register api --role backend   # inside a pane: give it a name
```

#### Start an agent

Press `Ctrl-b a`, then `n`. The form has everything filled in, so `Enter` is
enough; change what you want with the arrows:

- **Project**: the folder you are in. `←` `→` go through the other projects next
  to it, and typing part of a name or a path finds one. For an API and its web
  page, start one agent in each.
- **What to do**: the first thing to tell it. It can stay empty.
- **Own copy**: a git worktree on a new branch, in `<project>-worktrees` next to
  the project, so two agents on one repository do not write over each other.
  It is on by default when another agent already works in that repository.
- **Takes tasks**: whether other agents may give it work (see below).

ngmux names the agent, its window and its branch after the task or the project.
When the agent ends, its window stays as a shell in that folder.

You can also ask an agent for it in your own words ("start another agent in
~/src/web and have it build the login page"), or use the command:

```sh
ngmux agent new                                  # here, with every default
ngmux agent new ui --dir ~/src/web --role frontend
ngmux agent new --worktree "fix the login page"  # branch fix-the-login-page
```

A copy starts from the last commit: what you have not committed, and ignored
files such as `.env` or `node_modules`, are not in it. ngmux does not merge or
delete it. Once you have merged the branch, run `git worktree remove FOLDER`. The
first time in a folder, Claude Code and Codex may ask whether you trust it.

#### Agents that work together

Tell an agent to share its work, in your own words ("ask codex to review this"),
or do it yourself. Windows and sessions do not matter, only names:

```sh
ngmux agent ask codex "Review the diff of this branch in ~/src/api"
ngmux agent send codex "The API is on port 8081 now"   # no answer comes back
ngmux agent tasks          # who asked whom, and how it goes
ngmux agent wait 3         # print the answer to task 3 once there is one
ngmux agent cancel 3
```

**You decide who takes work.** An agent gets nothing from others until you press
`t` on it in the `Ctrl-b a` panel, or `set agent-tasks on` in the config file for
all of them. `ngmux` commands cannot do it, since agents run commands. That stops
mistakes, not a program set on fooling ngmux: it runs as your user.

- A busy agent gets the task when its turn ends. In an idle one ngmux types a
  line such as `ngmux: work on task #3 from claude` and a hook adds the text.
- Nothing is typed into an agent that waits for a permission, or while its input
  box may hold text of yours. It goes on after your next prompt.
- The answer is what the agent says at the end of its turn, and goes back to
  whoever asked. If you interrupt it, it fails or it is closed, that is told
  instead.
- An agent keeps its own permissions. Think twice before allowing one that runs
  without asking: it will act on what the others tell it.
- With the hooks installed, each session starts with a short note that tells the
  agent its name here, which others run, with their role and folder, and how to
  ask them. It also asks it to tell the others when it changes something they
  rely on, such as an API. When agents come or go, it hears with your next prompt.
- An agent can start another one, but what it wants from it is a task like any
  other: it waits until you allow it.
- After 20 tasks in a row without a prompt of yours, agents must ask you first.
- Codex cannot reach ngmux from its sandbox, so it asks you before it gives
  work to others. Receiving and answering need nothing.
- Tasks are kept in memory: they do not survive a restart, though the agents do.

Good to know:

- The hooks go in `~/.claude/settings.json` or `~/.codex/hooks.json`
  (`CLAUDE_CONFIG_DIR` and `CODEX_HOME` are honoured). Your own settings stay, a
  copy is left next to the file, and `ngmux agent uninstall claude|codex` removes
  only what ngmux added. Uninstall before deleting ngmux, or the agent will
  complain about a missing command.
- Quota used comes from Claude Code's status line, on subscription plans only,
  and from Codex's session file at the end of each turn. If you already have a
  status line in Claude Code it is left alone and usage shows as `?`.
- Claude Code reports an interrupted turn since 2.1.335; with an older one the
  agent stays `working` until its next turn ends.
- No agent says when its permission prompt was answered, so `Enter`, `y` or a
  digit typed in a blocked pane counts as the answer.
- Agents started by another agent (`codex exec` run by Claude Code, say) are not
  listed: the pane shows the one you talk to.
- An agent that is killed cannot say goodbye. Claude Code, and Codex on Linux,
  are cleared within seconds; elsewhere Codex stays listed until another agent starts in that pane, or until
  `ngmux agent report --state exited` there.
- Any other program can report too: every pane has its id in `NGMUX_PANE`, and
  `ngmux agent report --kind mytool --state working` is all it takes.

### Config file

ngmux reads the first of these that applies:

1. `$NGMUX_CONFIG`, if set.
2. Linux and macOS: `$XDG_CONFIG_HOME/ngmux/ngmux.conf` (when
   `XDG_CONFIG_HOME` is set), then `~/.config/ngmux/ngmux.conf` — the first
   that exists.
3. Otherwise the OS config directory: `%APPDATA%\ngmux\ngmux.conf` on Windows,
   `~/Library/Application Support/ngmux/ngmux.conf` on macOS.

The file is read when the server starts, so run `ngmux kill-server` (which
ends what runs in the panes) after editing it. One directive per line:

```
set prefix C-a
set history-limit 5000
set default-shell /bin/bash
set escape-time 25
set status-fg 0
set status-bg 4
set set-clipboard on
set theme dark
set pane-titles on
set confirm-kill on
set restore-sessions on
set restore-text on
set agent-tasks off
bind s split-vertical
bind v split-horizontal
bind S split-window -v
bind P passthrough
```

A `bind` takes the rest of the line as the command, arguments included.

`default-shell` is the program new panes run (default: `$SHELL` on Linux and
macOS, PowerShell when available on Windows). Words after the program are passed to it as arguments, e.g.
`set default-shell pwsh -NoLogo`. Put a path with spaces in double or single
quotes: `set default-shell "C:\Program Files\PowerShell\7\pwsh.exe" -NoLogo`.
Backslashes are kept as written. An unquoted path with spaces still works when
it is the whole value and names an existing file.

`escape-time` is how many milliseconds a lone `Esc` waits for the rest of an
escape sequence before it is sent on its own (default 25). Raise it on a slow
link if arrow keys misfire; lower it to `0` if an app inside ngmux feels
sluggish to react to `Esc`.

`theme` picks the colours of everything ngmux draws itself (status bar, pane
borders and titles, popups): `modern` (soft tones, needs 256 colours), `dark`,
`light` for light terminal backgrounds, or `mono` for no colour at all (bold,
underline and reverse video only). The last three use just the 8 basic colours,
so they work on old terminals. By default it is `modern` where the terminal the
server was started from has 256 colours and `dark` elsewhere, or whenever the
config sets colours of its own.
See [Colours](#colours) to change single colours on top of the theme.

`pane-titles` (default `on`) draws a title line above each pane of a split
window: the pane's number and the title its program set (or the window name).
Turn it `off` to give that row back to the panes.

`agent-tasks` (default `off`) lets every coding agent take work from the others
(see [Coding agents](#coding-agents)).

`restore-sessions` (default `on`) saves the sessions and brings them back when the
server starts, and `restore-text` (default `on`) also saves the text of the panes
(see [After a restart](#after-a-restart)).

`confirm-kill` (default `on`) makes `Ctrl-b x` and `Ctrl-b &` ask before closing
a pane or window. Your own `bind` of those keys, and the commands, never ask.

`set-clipboard` (default `on`) also copies a yank to the system clipboard (see
[Copying text](#copying-text)), so `Ctrl-b ]` is not the only way to get it
back. It also passes on copies made by apps inside a pane (Claude Code, nvim,
a nested tmux) with their own OSC 52, which then land in the paste buffer
too; ngmux never answers an app's request to read the clipboard. Turn it
`off` if you would rather ngmux never touch the clipboard; apps' copies are then ignored.

Unknown lines are logged and skipped, never fatal.

### Colours

Colours live in the same config file (see [Config file](#config-file) for
where it is read from) and, like every setting, apply when the server starts.

`set theme modern|dark|light|mono` picks the base look. Each key below then overrides
one colour of that theme, whichever theme it is; bold, underline and the rest
of the theme stay as they are.

| Key | Colours |
|-----|---------|
| `status-fg`, `status-bg` | the status bar's text and background |
| `session-fg`, `session-bg` | the session-name pill |
| `tab-fg`, `tab-bg` | other windows' tabs (default: the bar's colours) |
| `tab-active-fg`, `tab-active-bg` | the current window's tab |
| `tab-alert-fg`, `tab-alert-bg` | a hidden window with new output, and the `«` / `»` arrows pointing at one |
| `mode-fg`, `mode-bg` | the `ZOOM` / `COPY` pills |
| `border-fg` | pane dividers |
| `border-active-fg` | the dividers around the focused pane |
| `pane-title-active-fg`, `pane-title-active-bg` | the focused pane's title pill |

A value is a colour number `0`..`255`, a name (`black`, `red`, `green`,
`yellow`, `blue`, `magenta`, `cyan`, `white`), `bright-` plus a name for
8..15 (`bright-black` … `bright-white`), or `default` for the terminal's own
colour. Names are case-insensitive. A bad value is reported as a warning and
that line is ignored.

```
set theme dark
set status-bg black
set status-fg white
set session-bg magenta
set tab-active-bg bright-blue
set tab-active-fg black
set border-active-fg 214
```

`status-fg` is the bar's text and `status-bg` its background. Before this
release they were the other way round (`status-bg 4` turned the text blue);
swap the two values in an older config to keep its look.

### Troubleshooting

The daemon always logs to `<user cache dir>/ngmux/ngmuxd-<session>.log`
(`~/.cache/ngmux/` on Linux, `~/Library/Caches/ngmux/` on macOS,
`%LocalAppData%\ngmux\` on Windows) — the file is rotated (truncated) once it
passes 5 MiB. Set `NGMUX_DEBUG=1` before starting the daemon to also mirror
that output to stderr.

## Architecture

```
cmd/ngmux            CLI + daemon spawn (build-tagged per OS)
internal/
  protocol          length-prefixed JSON framing, client<->server messages
  ipc               transport: Unix domain socket / Windows named pipe
  config            ngmux.conf parser (prefix, binds, limits, colours)
  ptyx              pseudo-terminal wrapper (go-pty; embedded winpty fallback)
  vt10x             in-tree fork of hinshun/vt10x, the VT100/xterm emulator
  vterm             vt10x wrapper: raw bytes in, cell snapshot out, + scrollback
  layout            binary split tree -> pane rectangles; split / remove / resize
  render            composite panes + borders + status bar, ANSI frame diffing
  termio            client's real terminal: raw mode, size, resize events
  server            the daemon: sessions -> windows -> panes, broadcast loop
    session.go        one named session: ordered windows, current window, input
    status.go         the status bar: tabs, hints, messages, clicks
    window.go         one window: the pane split tree and focus
    copymode.go       per-pane frozen scrollback view, its keys and text copy
    select.go         mouse selection: drag, double and triple click
    command.go        free-form command line parser + dispatcher
    mouse.go          click-to-focus, border drag-resize, wheel-scroll
  clipboard         the system clipboard of the client's machine
  client            the thin half: connect, raw mode, forward input, blit frames
                     (also parses mouse sequences and the ':' prompt)
  e2e               daemon + client driven through a real pty
```

## Test

```sh
go test ./...
```

`internal/e2e` starts an in-process daemon, attaches a client over a real pty,
and checks that shell output reaches the screen, that splitting adds a pane, and
that detach stops the client.
