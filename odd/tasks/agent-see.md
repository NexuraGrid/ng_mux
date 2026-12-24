# agent-see

Phase 1 of `odd/proposals/agent-mode.md`: see which agents run in ngmux, what state each one is in, and jump to them.
Branch: to be created when work starts. Delivery: ask-on-risk. Runner: `go test -race ./...`.
State: **planned, not started** (2026-12-24). No code written. The user will say when to start.

## Specs

- S1 The outcome, in the user's words: "poder verlos y gestionarlos de buena forma".
- S2 Finished when, from the proposal: "Two agents show the correct state while panes are moved, through a permission prompt and an interrupt".
- S3 First adapters: Claude Code and Codex. OpenCode comes later.
- S4 Out of scope: messages, tasks and delegation (phase 2), automatic handoff and saved tasks (phase 3).

## Design notes from phase 0

Proposals, except where they cite evidence. Evidence is in `odd/tasks/agent-signals.md`.

- Each pane gets `NGMUX_PANE=<uid>`. All three agents passed that variable on to their hooks.
- State mapping for both adapters: `UserPromptSubmit` is `working`, `PermissionRequest` is `blocked`, `Stop` and `Interrupt` are `idle`. Do not use the `permission_prompt` notification: it arrives 6 s late.
- Still to decide: which event returns `blocked` to `working` after the user approves. `PostToolUse` is a candidate, but it only fires when the tool ends.
- Reports must be idempotent, and quick even when the daemon is gone: Codex allows an `Interrupt` hook 1 s by default.
- Agent commands resolve names or `NGMUX_PANE`, never change the visible window, and repaint only when the visible state changed. Today `execCommand` resets every client after each CLI command (`internal/server/command.go`).
- Usage: from the statusline in Claude Code and the session file in Codex. If it cannot be read, show "unknown".
- Save `last_assistant_message` on every `Stop`; phase 3 needs it.
- Installing an adapter is an explicit command that shows the change and keeps existing hooks and the existing statusline. Codex also needs the user to trust the new hook.

## Tasks

| ID | Specs | Work | Route | Status |
|----|-------|------|-------|--------|
| T1 | S1 | `NGMUX_PANE` in the pane environment, on every backend | inline | pending |
| T2 | S1, S2 | Agent registry and states in the daemon; `register`, `report`, `list`, `read`; the light repaint path | inline | pending |
| T3 | S1 | State markers in the status bar | inline | pending |
| T4 | S1 | Agents popup with jump-to-pane | inline | pending |
| T5 | S2, S3 | Claude Code and Codex adapters and their install command | inline | pending |
| T6 | S2 | README, help text and an end-to-end check with two agents | inline | pending |

Expected risk: item 2 or 3 for T5 (it edits the user's agent configuration), item 3 for protocol changes between an old daemon and a new client, item 4 for state shared with the broadcaster.

## Log

- L1 User (2026-12-24), verbatim: "Por ahora documenta todo sobre esto que me acabas de decir que no falte es nada es que tengo que hacer algo rapido  y seguimos ahorita  y despues arrancamos"
- L2 Next step: when the user says to start, create the branch and begin with T1.
