# Proposal: agent mode for ngmux

Status: proposal, no product code. Written 2026-12-23, revised 2026-12-24 with the phase 0 results (`odd/tasks/agent-signals.md`).
When a phase starts, it gets its own `odd/tasks/<feature>.md`. Next: phase 1, planned in `odd/tasks/agent-see.md`.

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
| Side effects | Every CLI command calls `resetAllClients` | Frequent status reports would force full repaints. Agent commands need their own path that repaints only when the visible state changed |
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

- An interrupted turn does not fire `Stop`. Adapters must also report the interrupt, or the agent stays `working` forever.
- `blocked` comes from the permission request itself. Claude Code's `permission_prompt` notification arrived 6 s later, long enough to type into the prompt.
- After an interrupt, Claude Code put the cancelled prompt back in its input box, and text typed next was appended to it. Idle does not mean the input box is empty.

### 3. Messages

Each agent has an inbox in the daemon. A message has an id, sender, recipient, kind (`message`, `task`, `handoff`, `system`), optional task id and body.

- Bodies travel in a new structured protocol message, not in the `exec` text line.
- **Recipient busy:** the message waits. Claude Code can receive it at the end of the turn through its `Stop` hook, which can keep the agent going with a reason.
- **Recipient idle, with a wake-up channel:** use it and type nothing. In Claude Code, a `Stop` hook with `asyncRewake` waits for a message and exits with code 2; this woke an idle session. The waiter must not outlive its session, only one may exist per agent, and its timeout must be renewed.
- **Recipient idle, without one:** ngmux pastes a short fixed prompt, "You have N ngmux messages, run `ngmux agent inbox`". The body is never typed into the terminal.
- **Recipient blocked:** nothing is typed, because the keys could answer a permission prompt. The message waits.
- The person may be typing in that pane: do not paste over an unfinished input. How to detect this reliably is open (Q4), but it only matters for agents without a wake-up channel.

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
2. That agent can no longer write anything, so ngmux assembles the handoff from what it already has: task description, latest checkpoint, the last assistant message saved from an earlier `Stop`, branch and `git status`, and the last lines of the pane.
3. The successor receives it marked **incomplete**, with the instruction to inspect the working tree before continuing.

The message in `StopFailure` is the error text, not the agent's work, so ngmux must save the last assistant message on **every** `Stop`. That is the minimum checkpoint, at no cost to the agent.

Trigger B is only as good as the last checkpoint, so agents should save one after each meaningful step, not only near the limit.

**Choosing the successor.** First match in the configured order that is `idle`, on a different account from the limited agent, below the threshold, and allowed for that role. With no match, the task becomes `waiting`, the user is notified, and it is retried when an agent becomes idle or the quota resets.

**One owner at a time.** Claude Code documents `quota_auto_resume_*` notifications, which suggests a limited session may resume by itself. Without protection, two agents would then edit the same files. So:

- commands carrying an old epoch are rejected;
- a returning agent is told that its task moved, before it continues;
- where the agent supports it, the adapter refuses tools for a task the agent no longer owns. A `PreToolUse` hook that denies was confirmed to stop a file write in Claude Code. It must cover shell commands as well as edit tools;
- elsewhere this is cooperative: ngmux cannot stop a process from editing files. If the old agent goes back to `working`, ngmux warns the user.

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

Versions tested: Claude Code 2.1.358, Codex CLI 0.178.0, OpenCode 1.19.6. **Seen** means observed in a live run, **history** means found in a real past session file, **docs** means documented only.

| Signal | Claude Code | Codex CLI | OpenCode (plugin events) |
|---|---|---|---|
| Working | `UserPromptSubmit` (seen) | `UserPromptSubmit` (seen) | `session.status` `busy` (seen) |
| Blocked | `PermissionRequest` (seen) | `PermissionRequest` (seen) | `permission.asked` (seen) |
| Idle | `Stop` (seen) | `Stop` (seen) | `session.idle` (seen) |
| Interrupted | `Interrupt` (seen) | `Interrupt` (seen) | `session.error` `MessageAbortedError`, then `session.idle` (seen) |
| Last answer | `Stop.last_assistant_message` (seen) | `Stop.last_assistant_message` (seen) | Not checked |
| Usage before the limit | Statusline `rate_limits` (seen) | `token_count.rate_limits` in the session file (seen) | Not found |
| Limit hit | `StopFailure` `rate_limit` (docs) | Session file: usage at 100 and `rate_limit_reached_type` (history) | `session.status` `retry` or `session.error`, to be checked |
| Wake when idle | `asyncRewake` (seen) | `codex queue` (exists, not tested) | Server API `prompt_async` (seen on a headless server, not on an open TUI) |
| Refuse a tool | `PreToolUse` deny (seen) | Not checked | Not checked |

All three passed `NGMUX_PANE` from the environment to their hooks or plugin.

Caveats:

- Claude Code sends `rate_limits` only to subscription users (or behind a gateway with spend limits), after the first response, and either window may be missing. The value moved up and down by one point between reports, so the threshold needs to fire once per window, not on every crossing.
- The statusline is a user-configured command, so the adapter must wrap it, not replace it.
- The Codex session file is an internal format, not a documented contract. Its path arrives in the hooks as `transcript_path`. A format change must degrade to "usage unknown", never to a wrong handoff. The report that names the reached limit had null usage windows, so the last known reset time must be kept.
- Codex runs a new or changed hook only after the user trusts it, so installing or updating the adapter needs that step.
- Codex gives `Interrupt` hooks 1 second by default and 3 at most: `ngmux agent report` must return quickly even if the daemon is busy or gone.
- `StopFailure` cannot influence the agent; it can only notify. That is enough here.

So Claude Code and Codex can both feed the **two** automatic triggers. OpenCode can be a successor and can hand off by running the command itself.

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
| 0. Signal check (run 2026-12-24) | Recorded real hook payloads from each agent; no product code | Main signals confirmed; the cells still open are listed in `odd/tasks/agent-signals.md` |
| 1. See | `NGMUX_PANE`, register, report, list, read, status markers, agents popup with jump-to-pane, Claude and Codex adapters | Two agents show the correct state while panes are moved, through a permission prompt and an interrupt |
| 2. Talk | Inbox, send, wait, delegate, tasks, message cap | A delegates to B and is told when B finishes; nothing is typed into a blocked pane |
| 3. Hand off | Tasks saved to disk, checkpoints, both triggers, successor choice, epochs, caps, pause | Simulated 85 % and `rate_limit` events each move a task exactly once, and a returning owner is rejected |
| 4. Comfort | More adapters, worktree help (starting agents and worktrees came first: `odd/tasks/agent-new.md`) | Defined when phase 3 is in use |

Handoff tests use a fake agent that emits the events, so no real quota is spent.

High-risk areas: protocol changes and client/daemon version mismatch, concurrency of ownership transfer, permissions, and editing the user's agent configuration.

## Open questions

| # | Question | Recommendation |
|---|---|---|
| Q1 | Which agents and accounts must phase 3 support first? | Claude Code and Codex, in both directions; both expose usage |
| Q2 | When the quota resets, does the task return to the original agent? | No, it stays with the successor |
| Q3 | Must tasks survive a daemon restart? | Not in phases 1-2. Yes from phase 3: `kill-server` is part of updating. Share the state file with `session-restore` (planned on its own branch) |
| Q4 | How to tell that the user is typing in an idle pane? | Avoid the problem with a wake-up channel (Claude Code). For the rest, show a visible notice instead of pasting |
| Q5 | Is 85 % right? | Start there, configurable; adjust with real use |

## Sources

- Claude Code [hooks](https://code.claude.com/docs/en/hooks) and [statusline](https://code.claude.com/docs/en/statusline)
- Codex [hooks](https://learn.chatgpt.com/docs/hooks) and [advanced configuration](https://learn.chatgpt.com/docs/config-file/config-advanced)
- OpenCode [plugins](https://opencode.ai/docs/plugins/) (event names were taken from its SDK types and a live run)
- Herdr [socket API](https://herdr.dev/docs/socket-api)
- [Orca](https://github.com/stablyai/orca)
