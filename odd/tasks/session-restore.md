# session-restore

Objective: ngmux remembers its sessions and builds them again after a reboot, a crash or `kill-server`.
Branch: `feat/session-restore` (from `main` at v0.11.0). Delivery: `ask-on-risk`. Runner: `go test -race ./...`.
State: **planned, not started** (2026-12-23). No code written. Resolve the open decisions before T1.

## Specs

- S1 The problem, in the user's words: "Hoy, si se reinicia la PC, se cae el servidor o alguien actualiza con kill-server, se pierde todo."
- S2 The outcome, in the user's words: "La idea es que ngmux recuerde las ventanas, los paneles y las carpetas, y los vuelva a armar al abrir."
- S3 Limit already explained to the user: the layout comes back, but not the programs that were running. A worker has to be started again.

## Open decisions (the user's)

The recommendations are proposals, not requirements.

- D1 When to restore: automatically when the server starts, or on request (for example `ngmux restore`). Recommended: automatic, with a config option to turn it off.
- D2 After an explicit `kill-server`: S1 includes updating through it, so sessions should come back. That leaves the question of how to close everything for good. Recommended: `kill-session` and closing the last pane forget a session; `kill-server` keeps it.
- D3 Whether to show the old scrollback text. Recommended: no. Logs can hold secrets, and this would write them to disk.
- D4 Whether to remember which command ran in each pane. Recommended: not in the first version, and never run one again without asking.

## What the code has today

- The server keeps everything in memory; nothing about sessions is written to disk.
- State to save: `session` (`name`, ordered `windows`, `cur`), `window` (`name`, `tree`, `active`, `zoom`) and `layout.Node` (`Orientation`, `Pane`, `Ratio`, children). `internal/server/session.go`, `internal/server/window.go`, `internal/layout/layout.go`.
- **ngmux does not know a pane's folder.** Nothing reads the child's working directory.
- `ptyx.Config.Dir` can already start a child in a folder on every backend, but `paneFactory` has no folder parameter (`internal/server/pane.go`).
- Since v0.9.2 the server starts with no sessions and the first attach creates the one it names. Restoring must not bring back the phantom session `0` (B22 in `odd/tasks/audit-backlog.md`).

## Main uncertainty: finding each pane's folder

To check before designing T2:

- Linux: read `/proc/<pid>/cwd` of the shell.
- macOS: no `/proc`; needs a system call (`proc_pidinfo`) that works without cgo, since releases are built with `CGO_ENABLED=0`.
- Windows: no simple supported way to read another process's folder, and PowerShell's `Set-Location` does not change the process's own one. The usual way is for the shell to report it with an escape sequence (OSC 7 or OSC 9;9), which needs a line in the user's prompt.
- Fallback when the folder is unknown or gone: the user's home, with a notice.

Many of the users are on Windows, so check this there first: it decides how useful the feature is for them.

## Acceptance ideas

- A file that is damaged, or written by a newer version, never stops ngmux from starting: it is set aside, logged, and ngmux opens normally.
- Writes are atomic (temporary file, then rename), so a power cut leaves the previous state intact.
- The file is readable only by its user, and has a version number.
- Each server (socket name) has its own file.
- Saving does not add noticeable latency: save shortly after a layout change, not on every keystroke.
- A pane that cannot be started does not prevent the others from coming back.

## Tasks

| ID | Specs | Work | Route | Status |
|----|-------|------|-------|--------|
| T0 | S2 | Settle D1-D4 with the user; try reading the folder on Linux, Windows and macOS | inline | pending |
| T1 | S2 | Versioned state file: save, load, atomic writes, damaged-file handling | inline | pending |
| T2 | S2 | Know each pane's folder and start panes in one | inline | pending |
| T3 | S1, S2 | Save on changes; rebuild sessions, windows, splits, names and focus | inline | pending |
| T4 | S1, S3 | Notice to the user, config option, README, e2e: stop the server, start it, compare | inline | pending |

Expected risk: item 1 (a persisted format) and item 4 (saving while sessions change).

## Log

- L1 User request (2026-12-23), verbatim: "Ok por favor documeta esto; Recuperar las sesiones después de un reinicio. Hoy, si se reinicia la PC, se cae el servidor o alguien actualiza con kill-server, se pierde todo. La idea es que ngmux recuerde las ventanas, los paneles y las carpetas, y los vuelva a armar al abrir. y dejalo para continuyarlo despues"
- L2 Agreed order: collect feedback on v0.11.0 first and test it on Windows Server 2016, then start here.
