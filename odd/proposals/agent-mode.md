# Proposal: agent mode for ngmux

Status: proposal, nothing implemented. Written 2026-12-23.
When a phase starts, it gets its own `odd/tasks/<feature>.md`.

## Idea

Run several coding agents (Claude Code, Codex, OpenCode, ...) in ngmux panes, and let ngmux:

- show who is working, blocked, done or out of quota;
- carry messages and delegated tasks between them;
- move a task to another agent **automatically** when its owner is about to run out of quota, or already has.

ngmux is the control desk, not another agent. It tracks state, delivers messages and applies fixed rules. It never calls a model; the agents do the thinking.

### What the user asked for (verbatim)

> "esto para que los ejentes se puedan comunicar entre si me entiendes y poder verlos y gestionarlos de buena forma al igual que si se le acaba los recursos este pueda avisar apra que el otro continue o delegue [...] entre estos se podran hablar delegar y aprender juntos"

> "Que sea automatico ya sea que el otro le avise o cuando ya se acabe mande el evento para que el otro se entere"

### Decided

- D1: handoff is automatic, with no confirmation step.
- D2: it has two triggers: the agent warns before the limit, or an event fires once the limit is hit.

Everything else below is a proposal.

### Non-goals

- Calling model APIs or holding provider credentials.
- Switching accounts or working around provider limits.
- A shared-learning store inside ngmux (see "Learning together").

## What exists today

| Piece | Today | Gap |
|---|---|---|
| Commands | One registry serves keys, the `:` prompt and the CLI (`internal/server/commands.go`) | No agent commands |
| Targeting | `-t sess:win.pane`; the pane is a position in the layout | The position changes when panes move. `:win` also switches the visible window (`resolveTarget`, `internal/server/command.go`) |
| Pane identity | `pane.uid` is unique within the daemon (`internal/server/pane.go`) | Not exposed to the user or the child process |
| Pane environment | Children inherit the daemon's; `NGMUX` holds the endpoint name | A process cannot tell which pane it is in. `ptyx.Config.Env` exists but `startPane` does not set it |
| Writing to a pane | `send-keys` | Raw keystrokes only, no delivery confirmation |
| Reading a pane | The emulator has `Snapshot` and `Freeze` | No command exposes them |
| Waiting | None | `exec` is one request and one reply |
| Command arguments | One text line, split by `tokenize` | Unsuitable for multi-line message bodies |
| Side effects | Every CLI command calls `resetAllClients` | Frequent status reports would force full repaints |
| Transport security | Socket or pipe limited to the current user | Any process of that user can send any command |

## Design

### 1. Identity

- Each pane gets `NGMUX_PANE=<uid>` in its environment. Hooks started by the agent inherit it, so they can report without knowing the layout.
- An agent is a pane plus a unique name, kind, account and optional role: `backend`, `claude`, `personal`, `writer`.
- The account label matters: two agents on the same subscription share quota, so one cannot rescue the other.
- Agent commands resolve names and never change the visible window.

### 2. State

| State | Meaning |
|---|---|
| `unknown` | Registered, no signal yet |
| `working` | A turn is running |
| `blocked` | Needs a person: permission or question |
| `idle` | Turn finished, can receive work |
| `limited` | Out of quota; stores the reset time if known |
| `exited` | The process ended |

"Done" belongs to a task, not to an agent: an idle agent may have finished or simply stopped.

State comes from hooks calling `ngmux agent report`. Reading the screen to guess state is a later fallback for agents without hooks; it breaks whenever their UI changes. A guessed state must never trigger a handoff.

### 3. Messages

Each agent has an inbox in the daemon. A message has an id, sender, recipient, kind (`message`, `task`, `handoff`, `system`), optional task id and body.

- Bodies travel in a new structured protocol message, not in the `exec` text line.
- **Recipient busy:** the message waits. Claude Code can receive it at the end of the turn through its `Stop` hook, which can keep the agent going with a reason.
- **Recipient idle:** ngmux pastes a short fixed prompt, "You have N ngmux messages, run `ngmux agent inbox`". The body is never typed into the terminal.
- **Recipient blocked:** nothing is typed, because the keys could answer a permission prompt. The message waits.
- The person may be typing in that pane: do not paste over an unfinished input. How to detect this reliably is open (Q4).

### 4. Tasks

A task has an id, description, one owner, a status (`open`, `active`, `waiting`, `done`, `failed`), its working directory, branch, latest checkpoint and an **owner epoch**, a number that increases on every transfer.

Delegating creates a task for another agent. The delegator gets a message when it finishes.

### 5. Automatic handoff

**Trigger A, warning before the limit (preferred).**

1. The agent's reported usage crosses a threshold (proposed: 85 %), or the agent itself runs `ngmux agent handoff`.
2. ngmux asks it for a final checkpoint: goal, done, pending, files touched, decisions, how to verify.
3. The agent writes it and stops. ngmux raises the epoch and gives the task to the successor.
4. If no checkpoint arrives before a deadline, continue as trigger B.

**Trigger B, the limit was already hit.**

1. A hook reports the limit. ngmux marks the agent `limited`.
2. That agent can no longer write anything, so ngmux assembles the handoff from what it already has: task description, latest checkpoint, last assistant message if the hook supplied it, branch and `git status`, and the last lines of the pane.
3. The successor receives it marked **incomplete**, with the instruction to inspect the working tree before continuing.

Trigger B is only as good as the last checkpoint, so agents should save one after each meaningful step, not only near the limit.

**Choosing the successor.** First match in the configured order that is `idle`, on a different account from the limited agent, below the threshold, and allowed for that role. With no match, the task becomes `waiting`, the user is notified, and it is retried when an agent becomes idle or the quota resets.

**One owner at a time.** Claude Code documents `quota_auto_resume_*` notifications, which suggests a limited session may resume by itself. Without protection, two agents would then edit the same files. So:

- commands carrying an old epoch are rejected;
- a returning agent is told that its task moved, before it continues;
- this is cooperative: ngmux cannot stop a process from editing files. If the old agent goes back to `working`, ngmux warns the user.

**Limits on automation.**

- Maximum handoffs per task (proposed: 3), then `waiting`.
- Maximum messages per task between agents (proposed: 20), to stop loops that burn quota.
- Every automatic action is shown in the status bar and logged.
- One command pauses all automation: `ngmux agent pause`.

### 6. Files

- Parallel tasks: one git worktree per writing agent.
- Handoff: the successor takes over the **same** worktree, because uncommitted work lives there. Only the owner writes in it.
- Creating worktrees automatically can wait; at first the user starts each agent in the right directory.

### 7. Interface

Proposed commands, names not final:

```
ngmux agent register NAME --kind claude --account personal --role writer
ngmux agent list [--json]
ngmux agent report --state working [--usage 72 --resets-at EPOCH]
ngmux agent read NAME [--lines 50]
ngmux agent send NAME            # body on stdin
ngmux agent inbox
ngmux agent wait NAME --state idle --timeout 10m
ngmux agent delegate NAME        # task on stdin
ngmux agent checkpoint           # body on stdin
ngmux agent handoff [NAME]
ngmux agent done
ngmux agent pause | resume
```

On screen: a state marker per window in the status bar, and an agents popup listing name, state, usage, current task and unread messages, with jump-to-pane.

Example settings:

```
set agent-mode on
set agent-handoff-threshold 85
set agent-fallback backend,codex-1,opencode-1
```

### 8. Integrations

Each agent kind has a small adapter that translates its hooks into `ngmux agent report`. The core knows nothing about specific vendors. Installing one edits the user's agent configuration, so it must be an explicit command that shows the change and preserves existing hooks.

| Signal | Claude Code | Codex CLI | OpenCode |
|---|---|---|---|
| Working | `UserPromptSubmit` | `UserPromptSubmit` | To verify |
| Blocked | `Notification`: `permission_prompt`, `agent_needs_input` | `PermissionRequest` | To verify |
| Idle | `Stop` | `Stop` or `notify`: `agent-turn-complete` | To verify |
| Usage before the limit | Statusline JSON: `rate_limits.*.used_percentage`, `resets_at` | Not found | Not found |
| Limit hit | `StopFailure` with `rate_limit` | Not found | Not found |

Caveats:

- Claude Code sends `rate_limits` only to subscription users (or behind a gateway with spend limits), after the first response, and either window may be missing.
- The statusline is a user-configured command, so the adapter must wrap it, not replace it.
- `StopFailure` cannot influence the agent; it can only notify. That is enough here.
- This comes from reading documentation, partly through summaries. Nothing was tested. Check it against the installed versions before building.

So today only Claude Code has documented signals for **both** automatic triggers. Codex and OpenCode can still be successors, and can hand off by running the command themselves.

### 9. Security

- Messages from another agent are untrusted input: label the sender, and never present them as the user's words.
- Delegating grants no permissions. Each agent keeps its own mode and prompts, and ngmux never answers one.
- An agent running without permission prompts will act on whatever it is sent. Accepting delegated work should be opt-in per agent.
- `NGMUX_PANE` identifies; it does not authenticate. Any process of the same user can already drive ngmux with `send-keys`.
- Pane contents and handoffs may contain secrets: keep them in memory, or in files only the user can read, and never put bodies in the daemon log.

## Learning together

Use a shared memory tool, such as Engram, configured in every agent. ngmux would only add a line to the handoff suggesting that the successor search it. Building a second memory store would duplicate that work.

## Alternatives considered

| Option | For | Against |
|---|---|---|
| **State in the daemon (proposed)** | Knows the panes, works for any agent, one place for rules | Daemon grows; state is lost on restart unless saved |
| Separate program using `send-keys` | ngmux barely changes | Needs pane reading and identity anyway; second process to run |
| MCP server as the only interface | Natural tools for agents | Does not cover hooks or the UI; could be added over the same commands later |
| Use Herdr | Exists; its API reads panes, prompts agents and waits for states | Not ngmux; no quota handoff found in its API docs |

Orca runs agents in parallel, each in its own worktree. Hermes was mentioned but has not been reviewed.

## Phases

Each one is useful by itself.

| Phase | Delivers | Finished when |
|---|---|---|
| 0. Signal check | Recorded real hook payloads from each agent; no product code | Each table cell above is confirmed or marked impossible |
| 1. See | `NGMUX_PANE`, register, report, list, read, status markers, Claude adapter | Two agents show the correct state while panes are moved |
| 2. Talk | Inbox, send, wait, delegate, tasks, message cap | A delegates to B and is told when B finishes; nothing is typed into a blocked pane |
| 3. Hand off | Checkpoints, both triggers, successor choice, epochs, caps, pause | Simulated 85 % and `rate_limit` events each move a task exactly once, and a returning owner is rejected |
| 4. Comfort | Agents popup, more adapters, saved state, worktree help | Defined when phase 3 is in use |

Handoff tests use a fake agent that emits the events, so no real quota is spent.

High-risk areas: protocol changes and client/daemon version mismatch, concurrency of ownership transfer, permissions, and editing the user's agent configuration.

## Open questions

| # | Question | Recommendation |
|---|---|---|
| Q1 | Which agents and accounts must phase 3 support first? | Claude Code hands off, Codex receives |
| Q2 | When the quota resets, does the task return to the original agent? | No, it stays with the successor |
| Q3 | Must tasks survive a daemon restart? | Not in phases 1-2; decide before phase 3 |
| Q4 | How to tell that the user is typing in an idle pane? | Prototype in phase 2; fall back to a visible notice instead of pasting |
| Q5 | Is 85 % right? | Start there, configurable; adjust with real use |

## Sources

- Claude Code [hooks](https://code.claude.com/docs/en/hooks) and [statusline](https://code.claude.com/docs/en/statusline)
- Codex [hooks](https://learn.chatgpt.com/docs/hooks) and [advanced configuration](https://learn.chatgpt.com/docs/config-file/config-advanced)
- OpenCode [plugins](https://opencode.ai/docs/plugins/) (event names were not found there)
- Herdr [socket API](https://herdr.dev/docs/socket-api)
- [Orca](https://github.com/stablyai/orca)
