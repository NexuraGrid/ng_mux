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
| T1 Worktree package | S5 | inline | open |
| T2 Daemon: `agent new`, `agent places`, folders | S1, S3, S6, S7 | inline | open |
| T3 Command and launcher | S1, S4, S6, S9 | inline | open |
| T4 Form in the panel | S2, S3, S7 | inline | open |
| T5 Agents know each other, README, live check | S8 | inline | open |

## Log

- L1 User (2026-12-24), verbatim: "si arranquemos ojo el usuario no sera el que tenga que escribir esas cosas largas me entindes le tendremos que facilitar la vida nosotros vamos entonces en orden  ngmux agent new, con --dir y --worktree, y despues con que los agentes se conozcan entre sí," followed by the list of the assistant's five proposals: worktree per agent, review and close, notifications, quota handoff, competition.
