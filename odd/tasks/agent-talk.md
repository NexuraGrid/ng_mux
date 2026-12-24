# agent-talk

Phase 2 of `odd/proposals/agent-mode.md`: agents send each other messages and tasks.
Branch: `feat/agent-talk`, from main `f2488c7`. Delivery: ask-on-risk. Tests: `go test -race ./...`, RED first.

## Specs

- S1 From the user: "fase 2: mandarse mensajes y repartirse tareas. Estar en ventanas distintas no debería ser un problema, porque ngmux ya identifica a cada agente por su pane, no por la ventana."
- S2 From the proposal: "A delegates to B and is told when B finishes; nothing is typed into a blocked pane".
- S3 `ngmux agent ask NAME TEXT` gives a task and its answer comes back by itself; `send` expects none; `tasks`, `task ID`, `wait ID` and `cancel ID` follow them. Text may come from stdin.
- S4 An agent gets work from others only after the user allowed it, in ngmux and not from a shell: `t` in the `Ctrl-b a` panel, or `set agent-tasks on` in the config file. Until then it waits and the sender is told. Answers to its own tasks always arrive.
- S5 Delivery: at the end of a turn through the `Stop` hook; to an idle agent by typing one fixed line, whose `UserPromptSubmit` hook adds the text. Never typed: to a blocked, limited or unknown agent, or over text the user has in the input box.
- S6 A task ends with the agent's answer, or fails: interrupted, error, out of quota, session ended or pane closed. The sender is told either way.
- S7 Tasks in a row without a prompt from the user are capped, so two agents cannot spend quota in a loop.
- S8 Not in this phase: saving tasks to disk, checkpoints, automatic handoff (phase 3).

## Tasks

| ID | Specs | Route | Status |
|----|-------|-------|--------|
| T1 Check delivery with real agents | S5 | inline | done, L2-L5 |
| T2 Tasks in the daemon | S1-S7 | inline | done, commit 1 |
| T3 Hooks that deliver | S5, S6 | inline | done, commit 1 |
| T4 CLI, panel, config, README | S3, S4 | inline | done, commit 1 |
| T5 Live check with Claude Code and Codex, independent verifier | S2 | inline + verifier | done, L6-L10 |

## Log

- L1 User (2026-12-24), verbatim: "Ok en este caso  mergua todo y vasmo con fase 2: mandarse mensajes y repartirse tareas. Estar en ventanas distintas no debería ser un problema, porque ngmux ya identifica a cada agente por su pane, no por la ventana. por favor". PR #44 merged as `f2488c7`.
- L2 Live, Claude Code 2.1.358 and Codex 0.178.0: a `Stop` hook answering `decision: block` with the text as `reason`, and a typed line whose `UserPromptSubmit` hook answers with `additionalContext`, both deliver. No command and no permission needed on the receiving side.
- L3 Both agents refused, or only repeated, text that came from "another agent" with nothing else said. They did the work once the text said that the user set the agent to accept tasks. So the permission must be real and given by the user (S4), and the text must say it.
- L4 Codex's sandbox refuses connecting to the socket (`Operation not permitted`), so a Codex that sends must run `ngmux agent ask` outside the sandbox, which asks the user. Receiving and answering use hooks, which run outside it.
- L5 Decision: no `asyncRewake` waiter. The typed line works in both agents and needs no process per session.
- L6 Live, both agents in one server and different windows, allowed with `t` in the panel: Claude Code gave Codex a task while it was busy, Codex got it at the end of its turn, answered, and idle Claude was woken with the answer; then the same from Codex to Claude, after the user approved Codex's command. Tests written together with the code, not before it.
- L7 Risk: item 4 (concurrency: timers and hooks from several processes) and item 2 (the permission to take work). Independent verifier.
- L8 Independent verifier: S1, S3-S5, S7, S8 met; one blocker and four defects, all fixed with tests. Two agents that asked each other waited forever: now an agent that waits for part of its task takes other work meanwhile, and gets each answer in the turn of the task it belongs to. Also: tasks of an agent that ends fail at once and are noticed with no client attached (every 5 s); Codex out of quota fails its task; only the exact typed line counts as ngmux's; answers go to the session that asked; a task whose hook ran out of time is given again.
- L9 Left as is: the permission is a guard against mistakes, not a lock (a program can attach a client of its own), and so is the cap on tasks in a row. README says the first.
- L10 Recheck by the verifier: all confirmed fixed; 600 random runs of two and three agents with interrupts, cancels and session changes left no task open and no answer in the wrong task. Two small leftovers fixed with tests: text pasted during a permission prompt, and cancelling part of an earlier task.
- L11 Native review of `392ab15` (risk, resilience, reliability): approved, nothing blocking. Open advisories, not fixed: an answer or message is lost if the hook runs out of time while passing it on (it stays in `agent task ID`); a killed Codex keeps its task `working`; `ask` does not say when a task waits because the input box may hold text; no test runs the hook command and `agent wait` against a live daemon.
- L12 The user asked to fix the advisories of L11 and then push and open the pull request. Done with tests: a hook says when it passed an answer or message on, and without that it is given again; the hook reports Codex's process on Linux, checked live by killing one (its task failed in 3.7 s); `ask` and the status bar say when a task waits for the user's next prompt; a test drives the hook command and `agent wait` against a real daemon. On macOS and Windows a killed Codex still goes unnoticed. The reviewers also feared that typing into a stuck pane blocks the daemon: it does not, `pane.write` only queues.
