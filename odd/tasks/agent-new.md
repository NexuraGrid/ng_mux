# agent-new

Start agents from ngmux, in any project or in a worktree of their own, and let them know each other. Moves "worktree help" of `odd/proposals/agent-mode.md` ahead of phase 3.
Branch: `feat/agent-new`, from main `f704ca6`. Delivery: ask-on-risk. Tests: `go test -race ./...`, RED first where a clear expected result exists.

## Specs

- S1 From the user: "ngmux agent new, con --dir y --worktree, y despues con que los agentes se conozcan entre sí".
- S2 From the user: "el usuario no sera el que tenga que escribir esas cosas largas me entindes le tendremos que facilitar la vida nosotros". The main path is a form: `n` in the `Ctrl-b a` panel. Folder, name, branch and defaults are worked out; the command is for scripts and agents.
- S3 From the user: "cada uno trabaje en un proyecto iferente pero se cominquen porque se complementan ejemplo uno hace el api y el otro la interfaz". The form offers the projects next to the present one.
- S4 From the accepted proposal: `ngmux agent new fix-login --kind claude "arreglá el login"` "crearía la rama, el worktree y el panel, y arrancaría el agente con la tarea" (the worktree with `--worktree`).
- S5 Worktrees go in `<repo>-worktrees/<name>` next to the repository, on a new branch called like the agent, from the present commit. If the agent cannot be started, the new worktree and branch are removed.
- S6 (assumption) When the agent ends, its pane stays as a shell in that folder.
- S7 Who takes work stays the user's decision (S4 of `agent-talk.md`): the form asks, the command cannot. What an agent gives to one it started is a task like any other, never the user's words.
- S8 Agents know each other: the note at the start of a session says who else runs, with kind, role and folder; the next prompt of the user brings changes to that. `agent list` and the panel show the folder. Agents are told to warn the others when they change something those rely on.
- S9 A new command against an older running daemon says to restart it and leaves no worktree behind; new hooks with an older daemon keep working.
- S10 Not here, next in the agreed order: review and merge from the panel, desktop notifications, quota handoff, the same task to several agents.

## Tasks

| ID | Specs | Route | Status |
|----|-------|-------|--------|
| T1 Worktree package | S5 | inline | done |
| T2 Daemon: `agent new`, `agent places`, folders | S1, S3, S6, S7 | inline | done |
| T3 Command and launcher | S1, S4, S6, S9 | inline | done |
| T4 Form in the panel | S2, S3, S7 | inline | done |
| T5 Agents know each other, README, live check | S8 | inline | done |

## Log

- L1 User (2026-12-24), verbatim: "si arranquemos ojo el usuario no sera el que tenga que escribir esas cosas largas me entindes le tendremos que facilitar la vida nosotros vamos entonces en orden  ngmux agent new, con --dir y --worktree, y despues con que los agentes se conozcan entre sí," followed by the list of the assistant's five proposals: worktree per agent, review and close, notifications, quota handoff, competition.
- L2 Decisions: the client makes the worktree and the daemon only opens the window, so a slow git never blocks the daemon. The pane runs `ngmux agent run SPEC` (base64) so no shell quotes the user's text; it continues an agent stopped with Ctrl-Z and leaves a shell. The folder of an agent comes from its hooks, in a report of its own, because a daemon from before this refuses a report with an unknown option (S9). The folder of a shell pane is known on Linux only.
- L3 Tests were written with the code, not before it, except for the worktree package.
- L4 Live, isolated server, Claude Code 2.1.358: two agents in different repositories; one named the other with role and folder when asked, gave it a task, and got the answer. `/clear` keeps the name; the end of the program frees it (found live, fixed with a test).
- L5 Live, Codex 0.178.0: starts with its text. Not checked: its hooks with this version, because this machine's Codex wanted 13 new or changed hooks trusted, which is the user's decision. Not checked either: Windows and macOS beyond compiling.
- L6 Risk: item 3 (shared code: hooks, `agent list`, window creation, panel input). Independent verifier.
- L7 Independent verifier: S1, S3, S4, S6, S9, S10 met; four blockers and six defects, all fixed with tests except the redraw after a resize (D5), which has none. An ellipsis in the text gave a bad branch name; a failed `git worktree add` left the branch and the folder; an agent without hooks could pass its words off as the user's (`--by`, from the mark agents leave in the environment); the folder of an agent stuck to a parent (now it stays only inside the same repository). Also: an agent that is not installed is refused before anything is made, copies of submodules and of repositories with their git folder elsewhere go outside, the panel shows the end of a long path.
- L8 Native review (risk, resilience, readability, reliability), lineage `review-ab6fdbd5cc7a2fa7`: one critical finding, the same failed `git worktree add`. Its correction `fix(worktree): take everything back when git fails halfway` was rejected by the validator: it could delete a file of the user's called `<repo>-worktrees`. The lineage ended escalated, not approved. Fixed afterwards with a test.
- L9 The `cmd/ngmux` tests ran themselves again in the panes they opened; `TestMain` stops that.
- L10 Recheck at `b1dc56d`: the four blockers are fixed. The fix for submodules had put a copy made from another copy inside `.git`; corrected with a test.
- L11 Second native review, lineage `review-f34a73f3794b479b` over `f704ca6..b1dc56d`: approved and acknowledged, no blocking finding. Its useful advisories are fixed with tests in the commit after it, which that review does not cover: a git older than 2.31 is refused before a branch is made, `docs` counts as taken when `docs/readme` exists, `~/` lists the folders of home, a failed start looks again at which names are free, control characters in a folder's name are not shown. Without a test: the form always sends its answer about tasks. Left open: git runs without a time limit in the form, so a very slow disk or a hanging git hook freezes that client.
- L12 Third native review, lineage `review-5703f1e674e16055` over `b1dc56d..8ea89ed` (resilience, reliability): approved and acknowledged. Two advisories left open: the loop in `fillAgentForm` that sends the answer about tasks and lists the agents again after a failure has no test, and `~/` with a home of `/` gives a doubled slash.
- L13 User (2026-12-24): "Si" to two pull requests. Strategy: stacked to main. First `feat/agent-worktree` (`internal/worktree` only), then `feat/agent-new` with the rest, based on it.
