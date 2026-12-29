# ADR-010: Verification Truth, Comparison Defaults, and Fail-Closed Policy

* **Status:** Resolved
* **Date:** 2026-12-26
* **Deciders:** Mohammed Refaat / gograft core team
* **Consulted:** `docs/GO_ANYTHING_PARITY_AND_UPGRADE_PLAN.md` (Phase 0, Findings F1–F9), ADR-008, amended ADR-009

---

## 1. Context & Problem Statement

A review of `main` (`c72d20d`, matching `v0.2.1`) documented in `docs/GO_ANYTHING_PARITY_AND_UPGRADE_PLAN.md` revealed that `gograft` could report passing verification results when a ported unit was wrong or unmeasured:

1. **F1 (False pass on CLI ports):** `internal/replay/replay.go` defaulted to `http_contract`, and `compareHTTPContract` only inspected `status_code`, `headers`, and `body` — never `stdout`, `stderr`, or `exit_code`. A CLI port printing `total=999999` instead of `total=100`, or exiting with code `7` instead of `0`, passed `replay`, `diff`, `verify`, and `gate` (whose replay check set no mode).
2. **F2 (Unimplemented pipeline reporting pass):** `gograft go` (`internal/app/hotpath/port.go`) accepted non-existent units, wrote an invented test case, returned fake pass results for unimplemented steps, and bypassed `store.Transition` with direct `SaveUnit` writes.
3. **F3 (Secret leaks in reports and terminal output):** Failing `fuzz` and `replay` runs wrote clear-text secrets (e.g., AWS-style keys) to `.gograft/reports/` and terminal/CI logs, and `gograft init` did not gitignore `.gograft/reports/`.
4. **F4–F7 (Unmeasured/empty verification passes):** `fuzz` passed with missing or non-existent targets and skipped execution errors; `bench` invented original latency as Go latency × 2.5; `profile` returned fixed placeholder candidates; `diff` passed on `0/0` cases.
5. **Evidence gap:** `ValidateEvidenceForUnit` (`internal/state/machine.go`) and `isEvidenceValidForProfile` (`internal/lift/lift.go`) enforced `schema_version` and `profile_version` only for `profile: "full"`, leaving `profile: "replay"` able to accept stale or pre-fix evidence.

This ADR establishes the mandatory verification-truth rules, comparison defaults, evidence invalidation, and output-redaction contract for Phase 0 (`v0.2.2` per amended ADR-009) and subsequent releases.

---

## 2. Decision

### 2.1 Default Comparison Mode Selection from Case Shape (F1)

Default comparison mode is derived from the **case shape**, never hardcoded to `http_contract`:

1. **HTTP cases** (cases with HTTP request/response shape — e.g., non-empty `Input.Method` or non-zero `ExpectedOutput.StatusCode`):
   - Default mode remains **`http_contract`** (compares `status_code`, `headers`, and `body`).
2. **CLI / subprocess cases** (non-HTTP cases — no `Input.Method` and `ExpectedOutput.StatusCode == 0`, typically carrying `Input.Argv`, `ExpectedOutput.Stdout`, `ExpectedOutput.Stderr`, or `ExpectedOutput.ExitCode`):
   - Default mode compares **`stdout`**, **`stderr`**, and **`exit_code`** using exact comparison.
   - **`stderr` policy (explicit decision): exact match by default (`expected.Stderr == actual.Stderr`).**
     - Empty expected (`""`) vs empty actual (`""`): **PASS**.
     - Empty expected (`""`) vs non-empty actual: **FAIL** (extra unexpected output on `stderr`).
     - Non-empty expected vs empty actual: **FAIL** (missing expected `stderr` output).
     - Non-empty expected vs different non-empty actual: **FAIL** (`stderr` mismatch).
     - Rationale: `stderr` carries real behavioral signal (diagnostics, warnings, error messages) and extra unexpected output must be caught. Volatile fields (timestamps, IDs, paths) must be handled explicitly via `.gograft/rules.json` wildcards/normalizers rather than silently discarding `stderr`.
   - `exit_code` must match exactly (`expected.ExitCode == actual.ExitCode`).
   - `stdout` must match exactly (`expected.Stdout == actual.Stdout`).
   - Side effects (`Effects`), when present on either expected or actual, continue to be checked via multiset equivalence.
3. **Explicit `--mode` override invariant:**
   - An explicit `--mode` (e.g., `exact`, `structural_json`, `error_equivalence`, `effect_multiset`, `http_contract`) still controls how the primary payload is compared.
   - **Hard invariant:** **no mode may ignore a non-zero or mismatched `exit_code` on a CLI case.** Whenever comparing a CLI case under any mode, if `expected.ExitCode != actual.ExitCode` (including any unexpected non-zero exit code when `0` was expected, or `0`/wrong code when a non-zero code was expected), comparison **must fail** with an `exit_code` mismatch.

### 2.2 Fail-Closed Verification Rules (F2, F4, F5, F6, F7)

In addition to `AGENTS.md` Execution Rules 1–11, every verification command and MCP tool must obey:

1. **Measure or fail:** A command or pipeline step that cannot execute or measure its work must return a non-zero error (`not supported` / unimplemented, naming the real CLI command to run when one exists). Placeholder, synthetic, fallback, or estimated data (such as invented test cases, `Go latency × 2.5`, fixed profiling candidates, or fake `"0 replay mismatches"`) is **prohibited**.
2. **Negative test required:** Every verification command (`replay`, `diff`, `verify`, `gate`, `fuzz`, `bench`, `profile`, `go`/`hotpath`, `lift`, `promote`, and their MCP equivalents) must have at least one automated negative test proving that a deliberately wrong port, missing target, missing unit/cases, or invalid state/evidence causes it to fail.
3. **Zero comparisons is a failure:** `0/0` cases, zero executed comparisons, or empty target inputs must **never** return `PASS`.
4. **State machine integrity:** All unit state changes must go through `store.Transition` under OS file locks. Direct `SaveUnit` bypasses of lifecycle guards are forbidden.

### 2.3 Invalidation of Old Evidence (F1, following ADR-008)

Following the fail-closed evidence versioning pattern established in ADR-008:

1. **Bump `profile_version` to `"1.2.0"`:**
   - Update `profile_version` from `"1.1.0"` to `"1.2.0"` (decoupled from product release version `v0.2.2` per amended ADR-009).
   - Keep `schema_version: "v2"` and `schemas/v2/evidence.schema.json`.
   - `schemas/v1/` remains **strictly frozen and untouched**.
2. **Require `profile_version: "1.2.0"` for BOTH `replay` and `full` profiles:**
   - Previously, only `profile: "full"` checked `schema_version`, `profile_version`, and `profile_checks`.
   - From `v0.2.2` onward, `ValidateEvidenceForUnit` (`internal/state/machine.go`) and `isEvidenceValidForProfile` (`internal/lift/lift.go`) enforce `schema_version == "v2"`, `profile_version == "1.2.0"`, and non-empty `profile_checks` (containing `"replay"` for `replay`, and the full required check set for `full`) for **both** `replay` and `full` profiles.
3. **Fail-closed rejection in `promote` and `lift`:**
   - `mark_verified`, `promote`, and `lift` reject any evidence with missing, older, or mismatched `profile_version` (or missing/stale `schema_version` / `profile_checks`) with a clear error message instructing the user to **`re-run gate`**.
4. **Re-verification impact:**
   - All CLI units already at `Verified`, `Shadow`, `Approved`, or `Cutover` produced under pre-`"1.2.0"` evidence **must be re-verified** by re-running `gograft gate` (or `gograft verify`) before `promote` or `lift`.
   - Any unit carrying `metadata.kind = "hotpath"` produced by the pre-fix `gograft go` command must be treated as unverified, reset, and re-verified once real verification runs.

*(Note: ADR-008's historical references to future `v1.2.0` / `v1.3.0` product tags for security rollout are superseded by amended ADR-009. Product tags follow `v0.x`, while `profile_version: "1.2.0"` identifies this verification-truth evidence contract.)*

### 2.4 Redaction Policy for Reports and Terminal Output (F3)

1. **Compare raw values in memory:** Replay, diff, fuzz, and comparator engines must compare raw, unredacted values in memory so format-preserving substitution never masks or creates behavioral mismatches. (Recorded cases persisted to `.gograft/cases/` remain redacted prior to disk write per Execution Rule 3.)
2. **Redact only on output via a shared redacting writer:** Every writer of `.gograft/reports/`, promoted cases, mismatch artifacts, and terminal/CI mismatch output (`stdout`/`stderr`) must route bytes through a single shared fail-closed redacting writer in `internal/redactor/`. Callers must reuse existing `internal/redactor` detectors and substitution logic — no ad-hoc or duplicated secret regexes.
3. **Fail closed on redaction error:** If redaction returns an error (for example, malformed declared JSON under strict mode), the write **must fail** and return an error without creating/overwriting the target file or emitting unredacted bytes to the terminal.
4. **Gitignore `.gograft/reports/`:** `gograft init` must include `.gograft/reports/` in `.gitignore` alongside `.gograft/local/` and capture files so generated reports are never committed by default.

---

## 3. Alternatives Considered

### Alternative A: Silently ignore `stderr` unless non-empty in expected output
- **Rejected:** Hides unexpected error messages, deprecation warnings, or panics emitted on `stderr` by a faulty port during happy-path runs. Exact `stderr` comparison with opt-in `.gograft/rules.json` wildcards is fail-closed and deterministic.

### Alternative B: Require `profile_version: "1.2.0"` only for `full` profile (keep `replay` unchecked)
- **Rejected:** CLI units verified under `--profile replay` were directly affected by F1. Leaving `replay` unchecked would allow false-pass evidence to reach `promote` and `lift`.

### Alternative C: Keep `gograft go`, `bench`, and `profile` placeholders behind a `"simulated"` warning label
- **Rejected:** Warning labels are easily missed by humans and automated MCP consumers. Failing closed with a non-zero error matches "measure or fail."

### Alternative D: Redact outputs before comparison
- **Rejected:** Substituting secrets before comparison can collapse two distinct secret/token values into identical formats or break structural parsing, producing false passes or false failures. Comparing raw values in memory and redacting strictly on output preserves both accuracy and fail-closed secrecy.

---

## 4. Consequences

### Positive
- Wrong CLI ports (bad `stdout`, bad `stderr`, or bad/non-zero `exit_code`) fail consistently across `replay`, `diff`, `verify`, `gate`, and MCP `verify_diff`.
- Old pre-fix evidence is deterministically rejected across both `replay` and `full` profiles with an actionable `"re-run gate"` message.
- Commands that cannot measure real behavior stop loudly instead of fabricating confidence.
- Secrets emitted by failing targets are redacted before reaching `.gograft/reports/` or terminal/CI logs, and `.gograft/reports/` is gitignored by default.

### Negative / Neutral
- Existing units verified under `profile_version: "1.1.0"` (or without `profile_version`) must re-run `gograft gate` / `gograft verify` before `promote` or `lift`.
- CLI ports that emit benign volatile text (e.g., timestamps) on `stderr` must declare explicit wildcard/normalizer rules in `.gograft/rules.json`.
- `gograft go`, `profile` (Go/TypeScript, and Python fallback paths), and `fuzz --promote-findings` return errors until Phase 1 implements real execution runners.
