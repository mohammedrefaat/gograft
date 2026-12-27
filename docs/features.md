# Features & Use Cases

`gograft` is an incremental migration orchestrator and behavioral verification engine for moving services and hot paths to modern Go—one verified unit at a time.

---

## Core Features

### 1. Dependency Wave Planning & Analysis
- Analyzes source codebases (**Go, Python, TypeScript, JavaScript, Ruby**) to build an import/call graph and topological migration waves (`gograft analyze`, `gograft status`).
- Orders work so leaf units with zero unresolved dependencies are migrated first (`Wave 0`), reducing integration risk.
- Persists durable unit state across a **10-state lifecycle** (`Planned → Recorded → Ready → In Progress → Verified → Shadow → Approved → Cutover → Completed`, plus `Blocked`) under `.gograft/units/` with atomic writes and OS file locks.

### 2. Sandboxed Behavioral Recording & Fail-Closed Redaction
- Captures real inputs, outputs, exit codes, and side-effects (`gograft record`, `--from-tests`, `--effects`).
- Executes legacy targets inside a restricted sandbox with **network access disabled by default** (Linux namespaces on Linux; best-effort process isolation on macOS and Windows).
- Runs dual-run volatility detection to automatically identify and normalize non-deterministic fields (timestamps, UUIDs, monotonic IDs).
- Applies **in-memory fail-closed secret redaction** before any fixture is written to disk (including `Input.Files`, `ExpectedOutput.ErrorMessage`, `Effects`, `[]byte`, `map[string]string`, `[]string`, and single-line JSON-escaped PEM keys), and routes `.gograft/reports/` (gitignored by `gograft init`), mismatch artifacts, and terminal mismatch output through a shared fail-closed redacting writer.

### 3. Concurrent Deterministic Replay & Differential Testing
- Replays recorded fixtures concurrently against the Go port (`gograft replay`), deterministically sorted by `case_id`.
- Supports multi-mode comparisons (`exact`, `structural_json`, `numeric_tolerance`, `http_contract`, `regex`, and side-effect diffs) via `gograft diff`. By default, HTTP cases use `http_contract` and CLI cases compare `stdout`, exact `stderr`, and `exit_code`; no `--mode` ignores a CLI `exit_code` mismatch, and `0/0` cases fail closed.
- Differential fuzzing (`gograft fuzz --target`) sends each mutated input to both original (`internal/origrunner/`, ADR-011) and target implementations (errors count as failures, `0/0` fails closed; `--promote-findings` saves redacted real **original** output). `gograft bench --target` benchmarks both original and Go targets across all recorded cases when an original spec or `--original-cmd` / `--original-url` is provided (or reports measured Go-only metrics otherwise — no estimated timing).

### 4. Commit-Tied Quality Gates & Evidence
- Enforces the `full` quality gate (`build`, `format`, `vet`, `staticcheck`, `race`, `govulncheck`, `replay`, `error_paths`, `api_compat`) via `gograft gate` or `--profile replay` for behavioral-only checks. Both profiles require `profile_version: "1.2.0"` and `schema_version: "v2"`.
- Writes v2 commit-tied evidence (`schemas/v2/evidence.schema.json`) under `.gograft/evidence/`, preventing units from advancing to `Verified` without matching evidence for the target commit SHA.

### 5. Strangler Front Door, Shadow Mode & Hot-Path Sidecars
- **Whole-Unit Strangler:** Reverse-proxy front door (`frontdoor`) with live shadow mirroring (`gograft shadow`, idempotent `GET`/`HEAD` by default) and instant `KILL_SWITCH=1` fallback.
- **Hot-Path Sidecars:** Scaffolds Go stdio JSON-RPC sidecars and client wrappers (`bridge`) with crash recovery and automatic fallback (`enable`, `disable`, `clean`, `report`, `map`). `gograft profile` runs real Python `cProfile`, Node `--cpu-prof`, and Go `pprof` profiling on explicit `--cmd`, `--profile-file`, or `unit.Original` (fails closed when missing/unsupported). `gograft go` / MCP `hotpath` require an existing unit and recorded cases, fail closed on unimplemented steps (naming the real CLI command to run), and stop before shadow activation (`EnableShadow` fails closed; run `gograft shadow` separately).
- **Human-Only Control Plane:** `approve`, `promote`, `lift`, `cutover`, `shadow`, and routing/kill-switch controls are strictly CLI-only and never exposed to MCP agents.

### 6. Autonomous Agent & MCP Integration
- Exposes **15 scoped tools** over `stdio` (`gograft mcp`, including read-only `audit_code`) with payload sanitization and server-side state machine enforcement.
- Non-destructive setup (`gograft setup --tool all`) for Claude Code, Codex, Cursor, Gemini, and OpenCode.

---

## Use Cases

### Use Case 1: Incremental Microservice Migration (Node.js / Python / TypeScript → Go)
**Scenario:** A team wants to rewrite a production Express/FastAPI service in Go without a high-risk big-bang cutover.
- **Workflow:** `init` → `analyze` → `record` (from tests or HTTP fixtures) → implement unit in Go → `replay` & `gate` → `shadow` live traffic → human `approve` & `promote` → `lift` when fallback traffic reaches zero.
- **Benefit:** Every endpoint or module is verified against recorded behavior before receiving production traffic, with instant rollback via `KILL_SWITCH=1`.

### Use Case 2: Hot-Path Offloading Without Full Rewrite
**Scenario:** A Python data worker or Node.js API has 2–3 CPU-heavy bottlenecks (hashing, JSON/record filtering, stats, parsing), and rewriting the entire app isn't justified yet.
- **Workflow:** `profile` → `bridge` (scaffolds Go sidecar + Python/JS/Ruby wrapper) → implement Go handlers → `record` → `replay` / `diff` → `fuzz --target` & `bench --target` → `gate` → `shadow` → `approve` / `promote` / `lift`. *(In `v0.2.2`, `gograft go` / `EnableShadow` fail closed on unimplemented steps and shadow activation—run the named CLI commands directly.)*
- **Benefit:** Keep the existing application runtime while moving hot functions to Go over stdio JSON-RPC with automatic fallback if the sidecar fails.

### Use Case 3: Legacy Go Modernization
**Scenario:** An older Go codebase (e.g., Go 1.14 monolith with global state) needs to be refactored into modular, idiomatic Go 1.27.5+ packages.
- **Workflow:** `gograft modernize` (creates `legacy/` and `modern/` scaffolds) → `record` → refactor package by package → `replay` & `gate` → `approve` & `lift`.
- **Benefit:** Proves refactored packages preserve observable behavior on all recorded and fuzzed inputs.

### Use Case 4: Guardrailed AI-Assisted Porting
**Scenario:** Using an AI coding agent (Claude Code, Codex, Cursor, Gemini, OpenCode) to port code across languages.
- **Workflow:** `gograft setup --tool all --yes` → agent runs `claim_unit` → `inspect_unit` → writes Go code → `verify_diff` → `run_gate` → `mark_verified` → `handoff` → human reviews and runs `approve` / `promote` / `lift`.
- **Benefit:** Agents cannot skip verification, forge commit evidence, or touch production routing.
