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
| T2 Tasks in the daemon | S1-S7 | inline | |
| T3 Hooks that deliver | S5, S6 | inline | |
| T4 CLI, panel, config, README | S3, S4 | inline | |
| T5 Live check with Claude Code and Codex, independent verifier | S2 | inline + verifier | |

## Log

- L1 User (2026-12-24), verbatim: "Ok en este caso  mergua todo y vasmo con fase 2: mandarse mensajes y repartirse tareas. Estar en ventanas distintas no debería ser un problema, porque ngmux ya identifica a cada agente por su pane, no por la ventana. por favor". PR #44 merged as `f2488c7`.
- L2 Live, Claude Code 2.1.358 and Codex 0.178.0: a `Stop` hook answering `decision: block` with the text as `reason`, and a typed line whose `UserPromptSubmit` hook answers with `additionalContext`, both deliver. No command and no permission needed on the receiving side.
- L3 Both agents refused, or only repeated, text that came from "another agent" with nothing else said. They did the work once the text said that the user set the agent to accept tasks. So the permission must be real and given by the user (S4), and the text must say it.
- L4 Codex's sandbox refuses connecting to the socket (`Operation not permitted`), so a Codex that sends must run `ngmux agent ask` outside the sandbox, which asks the user. Receiving and answering use hooks, which run outside it.
- L5 Decision: no `asyncRewake` waiter. The typed line works in both agents and needs no process per session.
