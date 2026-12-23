# reliability-copy-logs

Make ngmux feel trustworthy: copying works everywhere, reading logs of a busy worker is steady, nothing destructive or silent.
Branch: `feat/reliability-copy-logs`. Delivery: ask-on-risk (decide when publishing). Runner: `go test -race ./...`.

## Specs

- S1 "se deja un worker abierto y pues la persona va a leer los logs se pone como rara la herramienta": a scrolled-back view shows the same lines however much the worker prints, and costs no repaints while nothing on it changes.
- S2 "si abrfen desntro de la herramienta un micro o nano  o nvim o cosas asi y van a copiar algo no pueden hacerlo": text can be copied from any pane, mouse-tracking apps included, and reaches the system clipboard even when the terminal ignores OSC 52. Copying gives visible feedback, and Ctrl+C with a selection copies instead of interrupting.
- S3 "sienten que con cualquier cosa se va a romper o generar problemas": killing a pane or window asks first; command errors are visible; typing while scrolled back is never swallowed; the client always says why it ended.
- S4 "agregando mejor performance, optimizacion": lower keystroke echo latency and cheaper log floods, measured before and after.
- S5 "separaciones": read as separation of code responsibilities (assumption): split `internal/server/session.go`.
- S6 "si se peude mejroar un poco el disenio hacerlo": better-looking status bar and theme, still usable on 8-colour terminals.

## Tasks

| ID | Specs | Route | Status |
|----|-------|-------|--------|
| T1 frozen scrollback view | S1 | inline | in progress |
| T2 selection, keys, messages | S2, S3 | inline | pending |
| T3 native clipboard in the client | S2 | inline | pending |
| T4 confirm kill, exit reasons | S3 | inline | pending |
| T5 echo latency, flood cost | S4 | inline | pending |
| T6 status split, theme | S5, S6 | inline | pending |
| T7 docs and backlog | all | inline | pending |

## Log

- L1 (2026-12-23, user): "Quiero que mejoremos mucho lo que es la herramienta agregando mejor performance, optimizacion, separaciones y que se sienta mas seguiro utilziarla esto porque actualmente la estan utilizando y me dicen los usuarios que sienten que con cualquier cosa se va a romper o generar problemas ademas de que si abrfen desntro de la herramienta un micro o nano  o nvim o cosas asi y van a copiar algo no pueden hacerlo asi que ayudame con eso por favor para que se sienta mas seguira la herramienta de confianza y si se peude mejroar un poco el disenio hacerlo  adeams de mejorar el como se administra las cosas que aveces se ponen lentas las cosa dipo se deja un worker abierto y pues la persona va a leer los logs se pone como rara la herramienta asi que ayudame con todo eso si por faovr te lo agradeceria super mucho"
- L2 Causes found: copy-mode reads the live ring, so its view drifts once lines are evicted (default 2000); a pane in copy-mode never clears its dirty flag, so it is recomposed every tick; a drag selection vanishes on release, so a following Ctrl+C interrupts the child; the clipboard depends only on OSC 52; `Ctrl-b x` and `&` kill at once; command errors are painted on the status row and erased by the next refresh; a lost daemon ends the client silently.
