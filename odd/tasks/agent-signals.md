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
