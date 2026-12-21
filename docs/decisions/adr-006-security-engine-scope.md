# ADR-006: Security Engine Scope, Finding Model, and Staged Enforcement

* **Status:** Resolved
* **Date:** 2026-12-20
* **Scope:** `internal/audit/`, `internal/gate/`, `internal/mcp/`, `cmd/gograft/audit.go`, `schemas/v2/` (Tasks S0–S9)

---

## Context

As `gograft` orchestrates migrations from legacy codebases to Go, ported units need security checks that integrate directly with the existing quality gate, CLI, and MCP server. Earlier proposals suggested building a general-purpose standalone scanner, claiming "zero false positives," shipping an offline vulnerability database, adding `--fix` over MCP, and treating prompt-injection lint as a hard security boundary.

Those goals expand maintenance surface and conflict with `gograft`'s core execution rules (fail-closed honesty, local-only operation, and keeping human-only controls outside MCP).

---

## Decision

1. **Shared Engine & Entry Points:**
   - Build a single shared engine in `internal/audit/` backed by `golang.org/x/tools/go/packages` and `golang.org/x/tools/go/analysis/checker` (real type info, `Requires`/`ResultOf`, no `parser.ParseDir`).
   - Consume it from three surfaces:
     1. Gate check `security` (`internal/gate/`)
     2. CLI command `gograft audit` (`console`, `json`, `sarif`)
     3. Read-only MCP tool `audit_code` (sanitized via `sanitize.WrapUntrusted`)

2. **Explicit Non-Goals:**
   - **No zero-false-positive claims.** Intra-procedural analysis misses cross-function flows and produces false positives.
   - **Not a replacement for ecosystem scanners.** `gograft audit` complements `gosec`, `staticcheck`, `govulncheck`, CodeQL, and Semgrep; it focuses on migration security gates.
   - **No custom vulnerability database.** Dependency reachability stays delegated to `govulncheck`.
   - **No `--fix` or apply-fix tool over MCP.** Rules emit textual `fix_hint` guidance only.
   - **Prompt-injection lint is heuristic, not a security boundary.** The real MCP boundary remains Rule 4 (human-only `approve`, `promote`, `lift`, routing, `toggle_shadow`, `kill_switch`).

3. **Finding Model:**
   Every finding carries:
   - `RuleID` (e.g. `GA-SQLI`), `Severity` (`high` | `medium` | `low` | `info`), `Confidence` (`high` | `medium` | `low`)
   - `File`, `Line`, `Col`, `Message`, `FixHint`, `CWE`
   - Inline suppression uses `//ga:ignore <RULE-ID> <reason>` (reason is mandatory; empty reason does **not** suppress). Suppressed findings are still listed separately in every report.
   - All reports are sorted deterministically by `(File, Line, RuleID)`.

4. **Staged Enforcement (Aligned with ADR-008):**
   - **`v0.2.0` (Advisory):** Gate check `security` runs inside `gograft gate` and appears in scorecards as advisory (reported and recorded, non-blocking in `full`). Teams can opt in early with `--security=enforce`.
   - **`v0.3.0` (Required):** `security` (and `security_parity` when security cases exist) become required in `full`, accompanied by an evidence-schema bump so stale evidence is rejected fail-closed.

5. **Two-Phase Legacy Secrets Handling:**
   - **`v0.2.0` (S8a — Warn):** `gograft audit secrets`, `doctor`, `init`, and `record` scan legacy source trees using `internal/redactor.Detect`, reporting `file:line` and rule/kind without ever printing the secret value.
   - **`v0.3.0` (S8b — Redacted View):** `gograft view build` writes a best-effort redacted view to `.gograft/view/`. Because an agent with direct disk access can still read originals, the real boundary is running the agent inside a container/VM that mounts only the redacted view.
