# agent-see

Phase 1 of `odd/proposals/agent-mode.md`: see which agents run in ngmux, what state each one is in, and jump to them.
Branch: `feat/agent-see`. Delivery: ask-on-risk. Runner: `go test -race ./...`.
State: **built** (2026-12-24), not pushed.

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
| T1 | S1 | `NGMUX_PANE` in the pane environment, on every backend | inline | done, commit 1 |
| T2 | S1, S2 | Agent state in the daemon; `register`, `report`, `list`, `read`, `focus`; the light repaint path | inline | done, commit 1 |
| T3 | S1 | State markers in the status bar | inline | done, commit 1 |
| T4 | S1 | Agents popup with jump-to-pane | inline | done, commit 3 |
| T5 | S2, S3 | Claude Code and Codex adapters and their install command | inline | done, commits 2 and 3 |
| T6 | S2 | README, help text and an end-to-end check with two agents | inline | done, commit 3 |

Commits: 1 `feat(server): track coding agents per pane`, 2 `feat(agenthook): ...`, 3 `feat: agents panel and ngmux agent command`.

Expected risk: item 2 or 3 for T5 (it edits the user's agent configuration), item 3 for protocol changes between an old daemon and a new client, item 4 for state shared with the broadcaster.

## Log

- L1 User (2026-12-24), verbatim: "Por ahora documenta todo sobre esto que me acabas de decir que no falte es nada es que tengo que hacer algo rapido  y seguimos ahorita  y despues arrancamos"
- L2 Next step: when the user says to start, create the branch and begin with T1.
- L3 User (2026-12-24), verbatim: "Hola ahora si comenzemos"
- L4 State hangs off the pane (`pane.agent`, guarded by the session's lock) instead of a registry: it moves and dies with the pane. Commands use the existing `exec` message, so the protocol did not change; an older server answers "unknown command".
- L5 Decided: `blocked` ends with `PostToolUse` for the same tool (`--from blocked --for TOOL`), or at once when the user types Enter, `y` or a digit in that pane. The key is a guess, made only while the user is in that pane, because the event comes when the tool ends. It never produces `idle`.
- L6 From the hook docs: `PostToolUse` can arrive after an interrupt, `SessionStart` also fires on `compact` in the middle of a turn, and a subagent's tools fire the same hooks. A nested agent inherits `NGMUX_PANE`, so its reports must be told apart from those of a new agent (see L12).
- L7 Codex hooks go in `hooks.json`, so no TOML is edited. An existing Claude status line is left alone (usage unknown) rather than wrapped as the design notes proposed: running the user's command again needs the right shell on Windows, and nobody has asked for it.
- L8 S2, Claude Code 2.1.358 in an isolated server: idle, working, blocked, working 0.0 s after the answer, idle, interrupt to idle, removed on exit; usage and last answer read.
- L9 S2, two Codex 0.178.0 sessions at once: the same, with the blocked one moved to another window by `break-pane` and reached with `agent focus`; usage 62 % read at `Stop`.
- L10 Codex opens its command center beside the prompt and sends typed keys there. While finding that out, stray keys renamed and pinned one test session left by phase 0; no other session changed. Give Codex its prompt as an argument when scripting it.
- L11 Not checked: `StopFailure` with a real limit, Windows with real agents (it only passes `go vet`), trusting the hooks through `/hooks`.
- L12 An independent verifier reproduced two blockers and five smaller defects, fixed in one batch (commit 4). Nested and new agents are now told apart by facts: Codex hooks carry no agent variables of their own, so `CLAUDECODE` or a foreign `CODEX_THREAD_ID` means nested; Claude hooks carry `CLAUDE_PID`, and another session is nested while that process of the owner lives. Checked with real nested runs. Install now matches only whole commands and keeps the backup from before ngmux.
- L13 Left as is: with two permission prompts at once, answering one shows `working` until the next event.
- L14 Found live: Claude Code closed right after opening sends no `SessionEnd`. The server now drops agents whose process is gone, on `agent list` and once a minute.
- L15 The recheck confirmed L12 and found two mistakes in that fix, corrected with tests: a settings file with a repeated key is now refused instead of edited, and only commands run by ngmux itself are taken for its own.
- L16 Native review of `b47922b` (risk, resilience, reliability): approved, nothing blocking. Open advisories, not fixed: `agent read --last` prints control characters of the agent's answer; a named agent that exits hands its old usage and last answer to the next session; the "file as it was" message can point to a backup older than the user's later edits; a path with `$` or a backtick is not escaped in the hook command; a test uses pid 1, which fails on Windows.
- L17 The user asked to fix the five advisories of L16. Done with tests; a path that a shell would expand is refused by `agent install` instead of escaped.
