# gograft Plan v2: make verification true, then extend it

- **Date:** 2026-12-24
- **Checked against:** `main` at `c72d20d`. The comparator, replay, `internal/app`, `replay.go` and `verify.go` code is identical in `v0.2.1`.
- **Replaces:** the go-anything capability plan. Its tasks T1 to T11 are kept and re-ordered (section 6).

## 1. The decision

**Stop feature work. Ship a fix release first.**

gograft's promise is that a Go unit matches the original before it ships. Today a wrong port can pass, and several commands report results they never measured. New features would sit on top of that.

## 2. What is wrong today

"Reproduced" means I ran a locally built binary against a scratch project. "Read" means I found it in the code but did not run it.

| # | Finding | Evidence |
| :-- | :--- | :--- |
| **F1** | **A wrong CLI port passes `replay`.** A case recorded by `gograft record` expected `total=100`. A port printing `total=999999` passed, and so did one exiting with code 7. `diff` and `verify` also passed a wrong port, and `verify` marked the unit `Verified` with evidence. | Reproduced |
| **F2** | **`gograft go` passes work it never does.** It accepts a unit that does not exist and writes an invented test case. A handler returning an empty response got "0 replay mismatches" and reached `Shadow`. `approve` then accepted it. | Reproduced |
| **F3** | **Reports store secrets in clear text.** A fake AWS-style key printed by the target appeared on 6 lines of the `fuzz` report. A failing `replay` also wrote it to its report and to the terminal, so it can reach CI logs. `init` does not gitignore `.gograft/reports/`. | Reproduced (`fuzz`, `replay`), read (`verify`) |
| **F4** | **`fuzz` passes without testing.** It reports PASS with no target, and with a target that does not exist. | Reproduced |
| **F5** | **`bench` invents the original's timings** as Go latency × 2.5. | Reproduced |
| **F6** | **`profile` returns fixed data.** An empty TypeScript project got `parseTokenStream` in `src/parser.ts:88`. | Reproduced (TS), read (Go, Python fallbacks) |
| **F7** | **`diff` passes with zero cases** (0/0). | Reproduced |
| **F8** | **`lift` never re-runs verification** from the CLI: `ReplayRunner` is only set in tests. | Read |
| **F9** | **CLI `gate` and `verify` accept a dirty working tree.** Only the MCP path calls `requireCleanTree`. Outside git, `verify` records an all-zero commit SHA. | Read |

**Causes**

- **F1:** `internal/replay/replay.go` defaults to `http_contract`. `compareHTTPContract` in `internal/comparator/modes.go` compares status, headers and body, never `stdout` or `exit_code`. The gate's replay check sets no mode, so it uses the same default.
- **F2:** in `internal/app/hotpath/port.go`, `ReplayAndDiff` only compiles, `FuzzAndBench` returns `true`, `RunGate` only runs `go vet`, `EnableShadow` does nothing, and `SaveUnit` writes state directly, bypassing the state machine and file locks.
- **F4:** `ExecuteFuzz` never runs the original. It compares a mutated input's result with the seed's old expected output, and skips execution errors with `continue`.

**What held up:** `promote` refused the unit from F2 because it had no evidence. On a recorded CLI case, `replay --mode exact` passed the correct port and failed the wrong one.

**Until the fix ships**

- Pass `--mode exact` to `replay`, `diff` and `verify` for CLI units. Do not use `structural_json` for them: it failed a correct port too.
- Do not rely on `gate` or MCP `run_gate` for CLI units: `gate` has no mode flag.
- Do not use results from `go`, `fuzz`, `bench` or `profile`, including through MCP (`hotpath`, `fuzz_bench`, `profile`).
- Check `.gograft/reports/` and CI logs for secrets, and do not commit the folder unchecked.

## 3. Rules added to the old guardrails

The guardrails in `AGENTS.md` still apply. Add three:

1. **Measure or fail.** A command that cannot do a step returns a non-zero "not supported" error. No placeholder data, ever.
2. **Every verification command has a negative test:** a deliberately wrong port must fail it.
3. **Zero comparisons is a failure**, never a pass.

## 4. Phase 0: fix release (blocks everything)

Write **ADR-010** first: comparison defaults, fail-closed behaviour, and invalidation of old evidence. Each task is one PR with table-driven `testify` tests.

### P0.1 Compare what CLI programs actually output (F1) · S
- **Files:** `internal/replay/replay.go`, `internal/comparator/comparator.go`, `modes.go`
- **Change:** choose the default mode from the case shape. CLI cases compare `stdout` and `exit_code`; HTTP cases keep `http_contract`. An explicit `--mode` still wins, but no mode may ignore a non-zero exit code on a CLI case. ADR-010 decides `stderr`.
- **Tests:** wrong stdout, wrong exit code, extra output where none was expected, correct port, HTTP case unchanged.
- **Done when:** the F1 reproduction fails in `replay`, `diff`, `verify`, `gate` and MCP `verify_diff`.

### P0.2 Invalidate evidence produced by the old comparison (F1) · S
- **Files:** `internal/state/machine.go`, `internal/lift/lift.go`, `pkg/adapterkit`, `schemas/v2/evidence.schema.json`
- **Change:** bump `profile_version` and require it for **both** `replay` and `full` profiles, following the ADR-008 pattern. `promote` and `lift` reject older evidence.
- **Done when:** old evidence is refused with a "re-run gate" message.
- **Note:** CLI units already at `Verified` or later must be re-verified. Say so in the release notes.

### P0.3 Make `gograft go` fail closed (F2) · M
- **Files:** `internal/app/hotpath/port.go`, `usecase.go`, `cmd/gograft/go.go`, MCP `hotpath`
- **Change:** require an existing unit and recorded cases. Delete the invented case. Unimplemented replay, fuzz, gate and shadow steps stop the pipeline and name the command to run instead. Change state only through `store.Transition`.
- **Done when:** the F2 reproduction stops with a non-zero exit and the unit state is unchanged.

### P0.4 Redact all report and terminal output (F3) · M
- **Files:** `internal/app/fuzz/port.go`, `internal/replay/`, `cmd/gograft/replay.go`, `cmd/gograft/verify.go`, and every other writer of `.gograft/reports/`
- **Change:** one shared redacting writer for reports, promoted cases and printed mismatches. Compare the raw values in memory, redact only on output. Fail the write if redaction fails.
- **Done when:** with a failing `fuzz`, `replay`, `verify`, `diff` and `gate`, a planted fake key appears in no file under `.gograft/` and in no terminal output.

### P0.5 Stop false passes in `fuzz` and `diff` (F4, F7) · S
- **Files:** `internal/app/fuzz/`, `internal/app/diff/usecase.go`
- **Change:** `fuzz` requires a target, counts execution errors as failures, and fails on zero comparisons. Disable `--promote-findings` until P1.3, because promoted cases carry the wrong expected output. `diff` fails on zero cases.

### P0.6 Remove invented numbers from `bench` and `profile` (F5, F6) · S
- **Files:** `internal/app/bench/port.go`, `usecase.go`, `internal/app/profile/port.go`
- **Change:** `bench` requires a target and reports Go numbers only, with no original column or speedup. `profile` returns "not supported" for Go and TypeScript. Python drops its fallback candidates and percentages.
- **Done when:** none of the outputs in F5 or F6 can be produced.

### P0.7 Release and tell users · S
- `CHANGELOG.md` entry under **Security** and **Fixed** naming F1 to F7, with the re-verify step.
- Publish a GitHub security advisory for F1 and F3. Deprecate affected npm versions.
- Correct feature and roadmap text that describes `go`, `fuzz`, `bench` or `profile` as working.
- Find affected units: any with `metadata.kind = "hotpath"` should be reset and re-verified.

**Exit gate:** every F1 to F7 reproduction fails as it should, as an automated test, and `go test -race ./...` passes.

## 5. Phase 1: make it real

| ID | Task | Depends on | Size | Done when |
| :-- | :--- | :--- | :-: | :--- |
| **P1.1** | **Run the original.** ADR-011: where the original command or URL is stored per unit. Execute it in the sandbox. | Phase 0 | M | One shared runner returns real output and duration |
| **P1.2** | Real `bench`: all cases, both sides, same transport | P1.1 | M | A deliberately slow original shows a matching speedup |
| **P1.3** | Real differential `fuzz`: same mutated input to both | P1.1 | M | A planted divergence is found, a correct port passes, promoted cases hold the original's output |
| **P1.4** | `lift` re-runs verification on the copy and refuses without a runner (F8) | P0.2 | S | Breaking the port after `verify` blocks `lift` |
| **P1.5** | Clean-tree and real-SHA checks in CLI `gate` and `verify` (F9). Move `requireCleanTree` to a shared package | P0.2 | S | Dirty tree is refused |
| **P1.6** | `approve` requires the same valid evidence as `promote` | P0.2 | S | Approving without evidence fails |
| **P1.7** | Reconnect `gograft go` to the real diff, fuzz, bench and gate use cases | P1.2, P1.3 | M | A wrong handler stops the pipeline |
| **P1.8** | Real profiling: Python `cProfile` on a given entry command, then `node --cpu-prof`, then `pprof` | P1.1 | M | Results name functions that exist in the project |
| **P1.9** | Audit what this review skipped: redactor, sandbox, adapters, shadow routing, front door, MCP handlers, using the same "plant a fault" method | Phase 0 | M | Written findings, each with a test or an issue |

## 6. Phase 2 and later: the original tasks, re-ordered

| Order | Old task | Change from the old plan | Starts after |
| :-: | :--- | :--- | :--- |
| 1 | **T8** `doctor` fix hints | Unchanged | Phase 0 |
| 2 | **T1** provenance and staleness | Store the original command from P1.1 too. Advisory first (ADR-012) | P1.1 |
| 3 | **T3** obligations | Go and Python only at first. Advisory for one release, then required | T1, P1.4 |
| 4 | **T6** source maps | Meaningless until TypeScript profiling is real | P1.8 |
| 5 | **T5** shadow-driven fuzz | Needs a new step first: redacted request capture, with its own ADR. The journal keeps only mismatches and panics, with no request body or headers | P1.3 |
| 6 | **T2** MCP result paging | MCP text is already cut at 4,096 characters. Page before truncation with a small budget, or drop | P1.9 |
| 7 | **T4** `bench --explain` | Add bridge transport to `bench` first | P1.2 |
| 8 | **T11** demos | `demo/real-world/` already has two demos. Extend them, and include a wrong-port failure | P1.7 |
| 9 | **T9** packaging channels | No new channels until Phase 1 is done | Phase 1 |
| 10 | **T7** class exploration | Unchanged | T3 |
| 11 | **T10** new languages | **Frozen** until Phase 1 and T3 are done | T3 |

## 7. Decisions you need to make

| Decision | Recommendation |
| :--- | :--- |
| Release number. ADR-009 says `v1.x`; tags are `v0.x` | Follow the tags: ship `v0.2.2`, then amend ADR-009 |
| `go`, `profile` for Go/TS: fail, or keep with a "simulated" label | Fail. A label is easy to miss, and agents read these over MCP |
| Freeze new languages | Yes |

## 8. Limits of this review

- `go vet ./...` was clean and 59 packages passed `go test`. Two tests failed for reasons in my environment: one needs a module download, one needs `staticcheck` and `govulncheck`.
- `-race` and `gofmt` were not run.
- The Go module server was blocked, so I built with dependencies cloned from their GitHub tags, not verified against `go.sum`. Your repository was not modified.
- The tests for `hotpath`, `bench`, `fuzz`, `profile` and `diff` pass today, so green CI does not detect F2 or F4 to F7.
- P1.9 lists the areas not audited. Treat them as unverified, not as sound.

## 9. Per-PR checklist

- [ ] A negative test fails without the fix and passes with it
- [ ] `gofmt -s -w .`, `go vet ./...`, `go test -race ./...` are clean
- [ ] `schemas/v1/` untouched, `CGO_ENABLED=0` builds
- [ ] `pkg/adapterkit` does not import `internal/`
- [ ] `TestMCPDoesNotExposeHumanOnlyTools` passes
- [ ] Docs, `CHANGELOG.md` and `go run ./tools/genstatus` are updated

## Appendix: reproduce F1 (first negative test for P0.1)

```bash
mkdir /tmp/f1 && cd /tmp/f1 && git init -q . && gograft init --source=python .
printf '#!/bin/sh\necho "total=100"\n'    > orig.sh
printf '#!/bin/sh\necho "total=999999"\n' > port.sh
chmod +x orig.sh port.sh
gograft record --unit pay --cmd "./orig.sh"
gograft replay --unit pay --target "$PWD/port.sh"               # today: PASS (bug)
gograft replay --unit pay --target "$PWD/port.sh" --mode exact  # today: FAIL (correct)
```