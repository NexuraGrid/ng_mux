# agent-signals

Phase 0 of `odd/proposals/agent-mode.md`: check with real runs which signals Claude Code, Codex and OpenCode give.
Branch: `docs/agent-mode-proposal`. Delivery: ask-on-risk. No product code, so no test runner applies.

## Specs

- S1 From the proposal: "Recorded real hook payloads from each agent; no product code". Finished when "Each table cell above is confirmed or marked impossible".
- S2 Update the proposal with the review findings and what S1 shows.

## Tasks

| ID | Specs | Route | Status |
|----|-------|-------|--------|
| T1 Claude Code signals | S1 | inline | done, except `StopFailure` on a real limit |
| T2 Codex signals | S1 | inline | done, except waking an idle session and refusing a tool |
| T3 OpenCode signals | S1 | inline | done, except limits, refusing a tool and waking an open TUI |
| T4 Update the proposal | S2 | inline | done |

## Still open

Each one is needed only by the phase named.

- Phase 2: does `codex queue` reach a session that is open and idle in its own terminal?
- Phase 2: can ngmux prompt an OpenCode TUI that is already open?
- Phase 3: a live `StopFailure` with `rate_limit`. Capture it the next time the limit is reached; spending quota for it is not worth it.
- Phase 3: what OpenCode emits when its provider refuses for quota.
- Phase 3: refusing a tool from Codex and OpenCode.

## Log

- L1 User request (2026-12-24), verbatim: "Hola quiciera que revisaras lo que se subio anoche sobre lo de modo agentico me entiendes para haceralgo asi bien bueno que opinas que cosas podriamos meter mejoras y demas optimizacion copmunicacion gestiones"
- L2 The user accepted ("Bueno") updating the proposal and starting phase 0.
- L3 Method: recording hooks passed on the command line (Claude Code, Codex) and a project plugin (OpenCode), driven through a pseudo-terminal or, for OpenCode, its local server. Small prompts: a short answer, a command that needs permission, an interrupted long answer. The agents' main user settings files had the same checksums before and after.
- L4 Claude Code 2.1.358: `PermissionRequest` came at once and `Notification` `permission_prompt` 6 s later. Interrupting gave `Interrupt` (`reason` `stop` or `permission_denied`) and no `Stop`. An `asyncRewake` hook woke a session idle for 9 s in under 1 s. A `PreToolUse` deny stopped a `Write`.
- L5 Codex 0.178.0: same event names. No usage in the hook payloads, but `transcript_path` leads to a session file whose `token_count` records hold `rate_limits` (`primary` 300 minutes, `secondary` 10080 minutes, `used_percent`, `resets_at`).
- L6 A past Codex session that ran out ended with usage at 100, then a record with null windows and a `rate_limit_reached_type`, then `task_complete`. Whether `Stop` fires in that case is unknown.
- L7 OpenCode 1.19.6: `session.idle` can arrive twice for one turn, so reports must be idempotent. An abort also ends in `session.idle`.
- L8 Not verified: an attempt to drive the OpenCode TUI through the pseudo-terminal recorded no events; the results above come from its server.
- L9 Claude Code, after an interrupt: the cancelled prompt returned to the input box and the next typed text was appended to it. The recorded prompt was both texts joined.
- L10 Claude Code usage came as `five_hour` and `seven_day`, each with `used_percentage` and `resets_at`; the five-hour value moved between 4 and 5 across reports. Two past Claude sessions hold a `rate_limit` error record, but that shows the session file, not the `StopFailure` hook.
- L11 OpenCode ran a command without asking although the test project's `opencode.json` set `bash` to `ask`; the cause was not investigated. Setting the permission when creating the session through the API did ask.
- L12 Side effects of the tests: a little Claude and Codex quota was used, OpenCode used a free model, and short test sessions may appear in the agents' histories. Claude Code ran inside this repository because it was already trusted; no file was left in it.
- L13 User (2026-12-24), verbatim: "Por ahora documenta todo sobre esto que me acabas de decir que no falte es nada es que tengo que hacer algo rapido  y seguimos ahorita  y despues arrancamos". Phase 1 is planned in `odd/tasks/agent-see.md` and waits for the user.

## How to repeat the recordings

The scripts were temporary and are not in the repository.

- Recorder: a small program that appends the hook's stdin, a timestamp and `NGMUX_PANE` to a file. It prints a deny decision for `PreToolUse` when a marker file exists.
- Claude Code: `claude --model haiku --setting-sources project --settings FILE --strict-mcp-config --permission-mode manual`, with the hooks and `statusLine` in FILE. Run it in a folder that is already trusted.
- Claude Code wake-up: a second `Stop` hook with `asyncRewake: true` and a `timeout`, which waits for a file, writes the message to stderr and exits with code 2.
- Codex: one `-c 'hooks.EVENT=[{hooks=[{type="command",command="..."}]}]'` per event, plus `--dangerously-bypass-hook-trust -s read-only -a on-request`. That flag also runs any untrusted hook already configured, so check those first.
- Codex usage: read the `token_count` records of the file named by `transcript_path`.
- OpenCode: a plugin in `.opencode/plugins/` with an `event` handler, `opencode serve` on 127.0.0.1, then `POST /session`, `/session/ID/prompt_async`, `/session/ID/abort` and `/permission/ID/reply`.
