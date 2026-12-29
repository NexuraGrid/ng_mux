# agents-panel

Make the agents panel (`Ctrl-b a`) easy to read and to act on.
Branch: `feat/agents-panel`, from main `3d663bd`. Delivery: ask-on-risk. Tests: `go test -race ./...`.

## Specs

- S1: agents are grouped by project folder; the folder is the title of the group.
- S2: each agent shows its state in words with its age, coloured by state, and what it does with tasks in words.
- S3: window, pane position and quota show only for the selected agent, below the list.
- S4: the footer says what `t` does: "allow agent tasks".
- S5: `s` sends a task to the selected agent without leaving the panel.

## Tasks

| ID | Specs | Route | Status |
|----|-------|-------|--------|
| T1 Panel redesign | S1-S4 | inline | done: RED then GREEN in `internal/client/agents_test.go`, `go test -race ./...`, commit 6ed239a |
| T2 Send a task from the panel | S5 | inline | done: RED then GREEN, `go test -race ./...`, commit d84d82a |

## Log

- L1 User (2026-12-28): "esto de como se ven o como se le asignan tareas al agente se puede mejorar esto porque como ejemplo yo me perdi y no sabia lo de la t me gusta mucho lo de ver la carpeta de donde esta el otro agente seria bueno poder nno se agrupar o no se me entiendes la idea es mejora run poco este disenio y poder hacer las cosas mas claraas y faciles"
- L2 A mock-up with these specs was proposed, in two deliveries. User: "Si me cierra bien ese diseñio"
- L3 T2: a task sent from an attached client is the user's own, so it is delivered even to an agent that takes none from agents; the permission itself does not change. Risk: item 2.
- L4 Native review (risk, reliability): one critical finding, R3-001: typed keys ran as commands when the target agent left the list. Fixed with a test, validated, approved and acknowledged.
