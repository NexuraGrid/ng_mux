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
| T1 frozen scrollback view | S1 | inline | done, 80148bf |
| T2 selection, keys, messages | S2, S3 | inline | done, 80148bf |
| T3 native clipboard in the client | S2 | inline | done, 24df7d1 |
| T4 confirm kill, exit reasons | S3 | inline | done, 24df7d1 |
| T5 echo latency, flood cost | S4 | inline | done, 223174e |
| T6 status split, theme | S5, S6 | inline | done, 80148bf, 24919a8 |
| T7 docs and backlog | all | inline | done, 24919a8 |

## Log

- L1 (2026-12-23, user): "Quiero que mejoremos mucho lo que es la herramienta agregando mejor performance, optimizacion, separaciones y que se sienta mas seguiro utilziarla esto porque actualmente la estan utilizando y me dicen los usuarios que sienten que con cualquier cosa se va a romper o generar problemas ademas de que si abrfen desntro de la herramienta un micro o nano  o nvim o cosas asi y van a copiar algo no pueden hacerlo asi que ayudame con eso por favor para que se sienta mas seguira la herramienta de confianza y si se peude mejroar un poco el disenio hacerlo  adeams de mejorar el como se administra las cosas que aveces se ponen lentas las cosa dipo se deja un worker abierto y pues la persona va a leer los logs se pone como rara la herramienta asi que ayudame con todo eso si por faovr te lo agradeceria super mucho"
- L2 Causes found: copy-mode reads the live ring, so its view drifts once lines are evicted (default 2000); a pane in copy-mode never clears its dirty flag, so it is recomposed every tick; a drag selection vanishes on release, so a following Ctrl+C interrupts the child; the clipboard depends only on OSC 52; `Ctrl-b x` and `&` kill at once; command errors are painted on the status row and erased by the next refresh; a lost daemon ends the client silently.
- L3 RED on main: the scrolled view moved under a flood and stayed dirty, typing while scrolled back was swallowed, Ctrl-C after a selection did not copy. GREEN on the branch.
- L4 Real binary, before -> after: key echo median ~20 ms -> ~1 ms; daemon CPU with a flooding worker 124% -> 76%; bytes sent while scrolled back over it 11 KiB/s -> 0; emulator log flood ~9 -> ~13 MB/s. nano drag now reaches the native clipboard; micro Alt+drag copies; crash and exit reasons shown.
- L5 Not checked: real nvim (not installed here), real Windows (cross-compiled and vetted only; CI gains a clipboard round-trip test), macOS.
- L6 Review (three lenses) found two real defects, fixed in 9e55b21 with RED/GREEN tests: keys typed after a mouse copy were swallowed, and a double click on a blank spot paused the pane. A third finding (swapped `modern` bar colours) was a false positive, now pinned by a test. The review has no approval: its validator could not read the renderer source and gave no verdict.
- L7 User request (2026-12-23): "Saquemos la nueva release y ya despues reciviremos feedback de nuestros usuarios". Released as v0.11.0.
