# session-restore

Objective: ngmux remembers its sessions and builds them again after a reboot, a crash or `kill-server`.
Branch: `feat/session-restore` (from `main` at v0.11.0). Delivery: `ask-on-risk`. Runner: `go test -race ./...`.
State: done, not published (2026-12-24).

## Specs

- S1 The problem, in the user's words: "Hoy, si se reinicia la PC, se cae el servidor o alguien actualiza con kill-server, se pierde todo."
- S2 The outcome, in the user's words: "La idea es que ngmux recuerde las ventanas, los paneles y las carpetas, y los vuelva a armar al abrir."
- S3 Limit already explained to the user: the layout comes back, but not the programs that were running. A worker has to be started again.

- S4 What must come back, in the user's words (2026-12-24): "si se apaga el pc por algun motivo no se pierdan las pestañas o las paneles y lo que hay en estos" and "me interesa guardar todo osea lo que habia en las pantallas y las ventanas que tenia y demas demanera que si tenia un claude y pasa algo pueda volver a ver el claude con lo que estaba haciendo".
- S5 "las cosas que cierre a proposito si se pierden": what the user closes does not come back.

## Decisions

- D1 Restore automatically when the server starts; `set restore-sessions off` turns it off and deletes what was saved.
- D2 `kill-session` and closing the last pane forget a session; `kill-server`, a signal, a crash or a power cut keep it.
- D3 The text of the panes is saved (S4), readable only by the user; `set restore-text off` leaves it out.
- D4 A Claude Code or Codex conversation is opened again by its session id. Nothing is sent to it. Other programs are not run again: their text shows what they were.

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
| T1 | S2, S4 | Versioned state on disk: atomic writes, damaged files set aside; pane text as ANSI | inline | done |
| T2 | S2 | Know each pane's folder (Linux, macOS, Windows, OSC 7 / 9;9) and start panes in one | inline | done |
| T3 | S1, S2, S4, S5 | Save on changes and on stop; rebuild sessions, windows, splits, text, agents | inline | done |
| T4 | S1, S3 | Attach after a restart, notice, config options, README, e2e, check on real Windows | inline | done |

Expected risk: item 1 (a persisted format) and item 4 (saving while sessions change).

## Log

- L1 User request (2026-12-23), verbatim: "Ok por favor documeta esto; Recuperar las sesiones después de un reinicio. Hoy, si se reinicia la PC, se cae el servidor o alguien actualiza con kill-server, se pierde todo. La idea es que ngmux recuerde las ventanas, los paneles y las carpetas, y los vuelva a armar al abrir. y dejalo para continuyarlo despues"
- L2 Agreed order: collect feedback on v0.11.0 first and test it on Windows Server 2016, then start here.
- L3 User request (2026-12-24), verbatim: "necesito que por favor me ayudes con algo a hacer la otra parte que hablamos y es que si se apaga el pc por algun motivo no se pierdan las pestañas o las paneles y lo que hay en estos de ngmux , ya que actualmente si se apaga se pierden cosas y pues ngmux lo utilizan en servidores"
- L4 Answer on D1-D4 (2026-12-24), verbatim: "si yo entiendo que las cosas que cierre a proposito si se pierden, y pues me interesa guardar todo osea lo que habia en las pantallas y las ventanas que tenia y demas demanera que si tenia un claude y pasa algo pueda volver a ver el claude con lo que estaba haciendo se puede o ya esta asi?"
- L5 Folders: Linux `/proc`, macOS `proc_pidinfo` by raw system call (compiled, never run on a Mac), Windows the process's own block. PowerShell tells neither Windows nor the terminal, so its folder is read from the `PS C:\src>` on the screen, or from OSC 7 / 9;9 if the prompt sends one. Checked on Windows 10 19045.
- L6 A shutdown ends the shells too, maybe before the daemon. So a pane that is gone counts only when it is still gone 2 s later, and what the end of the last session deletes can be undone for 1 s by a signal (Windows: `SM_SHUTTINGDOWN`).
- L7 Evidence: `go test -race ./...`; `TestSessionsSurvive` ends a real daemon with SIGKILL, SIGTERM, SIGTERM after its shells, and `kill-server`. By hand: a daemon killed on Windows with PowerShell panes and a stand-in agent; a real Claude Code conversation resumed on Linux. That Windows run found that a prompt broken by a narrow pane was not recognized; fixed, with a test.
- L8 An independent verifier reproduced nine defects, all fixed with a test each: shells that cannot start after a restore wiped the state; a failed text write deleted the old text; a partial restore was saved over; losses were confirmed together, not one by one; a conversation or folder that was not available once was dropped; `restore-text off` left texts that had been set aside; closing by command was not final at once; an old `closed.json` could come back; the text of a zoomed pane was broken at the tiled width.
- L9 Known limits: while vim or another full-screen program runs, the text saved is what it shows, without the last screen of the shell below it. The folder lookup on macOS has not run on a Mac.
- L10 The recheck confirmed the nine fixes and found that one stopped all saving once a restored pane ended before anyone used the server. Now what was restored is copied to `<server>.bad` once, and saving goes on.
- L11 Native review of 16de5e2..2907c30 (risk, resilience, reliability): one critical finding, a shutdown signal that came during a save was forgotten and the state deleted. Fixed with a test, validated, approved and acknowledged. Its warnings were fixed afterwards: network paths named by what a pane shows, folders on a drive that is down, the answer to `kill-server`, and the order in which closing a session counts as use. `promptDir` reading past the last line was no defect: `Line` returns nothing there.
