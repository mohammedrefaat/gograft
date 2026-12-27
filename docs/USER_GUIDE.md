# gograft: Comprehensive User Guide

Welcome to the definitive user and operator guide for **gograft**. This document provides end-to-end instructions for engineers and AI agents migrating legacy software to modern Go using incremental, verified behavioral strangler patterns.

---

## Table of Contents

1. [Introduction & Core Philosophy](#1-introduction--core-philosophy)
   - [What is gograft?](#what-is-gograft)
   - [The Strangler Fig Architecture](#the-strangler-fig-architecture)
   - [Why Not Pure AST Translation?](#why-not-pure-ast-translation)
   - [The Parity Principle & Disclaimer](#the-parity-principle--disclaimer)
2. [Installation & Workspace Setup](#2-installation--workspace-setup)
   - [System Prerequisites](#system-prerequisites)
   - [Building and Installing the CLI](#building-and-installing-the-cli)
   - [Verifying Your Environment (`doctor`)](#verifying-your-environment-doctor)
3. [Core Concepts & Mental Model](#3-core-concepts--mental-model)
   - [The 10-State Unit Lifecycle](#the-10-state-unit-lifecycle)
   - [Durable State vs. Local Leases](#durable-state-vs-local-leases)
   - [Dependency Waves & Topological Planning](#dependency-waves--topological-planning)
   - [Evidence Profiles (`replay` vs. `full`)](#evidence-profiles-replay-vs-full)
   - [The Human-Only Control Boundary](#the-human-only-control-boundary)
4. [CLI Command Reference](#4-cli-command-reference)
   - [Standard Exit Codes](#standard-exit-codes)
   - [`init` & `modernize`](#gograft-init--modernize)
   - [`status`](#gograft-status)
   - [`doctor`](#gograft-doctor)
   - [`analyze`](#gograft-analyze)
   - [`record`](#gograft-record)
   - [`replay`](#gograft-replay)
   - [`diff`](#gograft-diff)
   - [`gate`](#gograft-gate)
   - [`shadow`](#gograft-shadow)
   - [`cutover`](#gograft-cutover)
   - [`verify`](#gograft-verify)
   - [`approve`](#gograft-approve)
   - [`promote`](#gograft-promote)
   - [`lift`](#gograft-lift)
   - [`migrate`](#gograft-migrate)
   - [`template` & `setup`](#gograft-template--setup)
   - [`mcp`](#gograft-mcp)
5. [End-to-End Migration Tutorials](#5-end-to-end-migration-tutorials)
   - [Tutorial A: Go-to-Go Modernization](#tutorial-a-go-to-go-modernization)
   - [Tutorial B: Python Service Migration](#tutorial-b-python-service-migration)
   - [Tutorial C: TypeScript / Node.js CLI Migration](#tutorial-c-typescript--nodejs-cli-migration)
6. [Working with Autonomous AI Agents & MCP](#6-working-with-autonomous-ai-agents--mcp)
   - [Configuring the MCP Server](#configuring-the-mcp-server)
   - [The 15 MCP Tools](#the-15-mcp-tools)
   - [Agent Operating Loop](#agent-operating-loop)
   - [Prompt Injection Defenses & Fail-Safe Controls](#prompt-injection-defenses--fail-safe-controls)
7. [Safety, Redaction & Sandboxing](#7-safety-redaction--sandboxing)
   - [Fail-Closed In-Memory Redaction](#fail-closed-in-memory-redaction)
   - [Dual-Run Volatility Detection & Normalization](#dual-run-volatility-detection--normalization)
   - [Execution Sandboxing & Isolation Tiers](#execution-sandboxing--isolation-tiers)
8. [Traffic Shadowing & Emergency Kill Switch](#8-traffic-shadowing--emergency-kill-switch)
   - [Running in Shadow Mode](#running-in-shadow-mode)
   - [Testing the Emergency Kill Switch](#testing-the-emergency-kill-switch)
   - [Final Strangler Lift](#final-strangler-lift)
9. [Key Go Semantic Traps & Edge Cases](#9-key-go-semantic-traps--edge-cases)
10. [Troubleshooting & FAQ](#10-troubleshooting--faq)

---

## 1. Introduction & Core Philosophy

### What is gograft?

`gograft` is an incremental migration framework and verification harness that safely rewrites software into idiomatic Go **one bounded unit at a time**.

Instead of risking an all-or-nothing "big-bang" rewrite that takes months and often fails in production, `gograft` applies the **Strangler Fig pattern**. It decomposes an existing application into topological dependency waves, captures behavioral test vectors from the original system in an isolated sandbox, and systematically proves that the ported Go implementation matches recorded behavior before production traffic is switched over.

### The Strangler Fig Architecture

In a `gograft` migration, the original application and the modern Go implementation coexist behind an intelligent front door:

```mermaid
flowchart TD
    Client["Client / User Traffic"] --> FD["Go Front Door Router / Proxy"]
    FD -->|Unit in Cutover State| GoUnit["Modern Go Unit"]
    FD -->|Unit Unmigrated or Blocked| OriginalApp["Legacy Application"]
    FD -.->|Shadow Mode: Mirror Traffic| ShadowPool["Async Shadow Comparator"]
    ShadowPool -.-> OriginalApp
    ShadowPool -.-> GoUnit
    GoUnit --> KS{"Emergency Kill Switch?<br/>(ENV / Signal)"}
    KS -->|Active (KILL_SWITCH=1)| OriginalApp
    KS -->|Normal| Output["Verified Response"]
```

1. **Incremental Replacement:** You port low-dependency leaf units first, followed by upstream callers.
2. **Instant Reversibility:** If any regression or unexpected divergence occurs under real-world conditions, an emergency kill-switch instantly reverts routing back to the original application without requiring code deployments.
3. **Safe Retirement (`lift`):** Once fallback traffic reaches zero and the entire service is migrated, `gograft lift` removes the legacy shim and produces a clean, standalone Go binary.

### Why Not Pure AST Translation?

Automated source-to-source compilers (transpilers) produce unmaintainable, unidiomatic Go (frequently littered with pointer gymnastics, artificial classes, and alien design patterns).

`gograft` decouples **code generation** from **orchestration and verification**:
- **You or your AI coding agent** write natural, idiomatic Go leveraging Go standard libraries and best practices.
- **`gograft`** acts as the objective arbiter: analyzing call graphs, capturing behavioral evidence, replaying traffic, enforcing strict quality gates, and persisting state outside transient chat contexts.

### The Parity Principle & Disclaimer

> [!IMPORTANT]
> **Parity is claimed ONLY for recorded, observed, and fuzzed inputs.**
> Passing behavioral checks proves equivalence under the recorded test vectors and distributions. It is **not** a mathematical guarantee of semantic equivalence across untested execution paths. Teams must review test coverage and behavioral diffs before full traffic cutover.

---

## 2. Installation & Workspace Setup

### System Prerequisites

- **Go:** Version 1.27.5 or later installed (`go version`).
- **Git:** Version 2.30+ installed.
- **Operating System:**
  - **Linux (x86_64 / arm64):** Full Tier 1 sandboxing (unprivileged user namespaces, network isolation, bind mounts).
  - **macOS / Windows:** Tier 2 sandboxing (process isolation, temporary directories, environmental scrubbing).
- **Target Runtime (if migrating from external languages):**
  - Python 3.10+ (for Python migrations).
  - Node.js 18+ (for TypeScript/JavaScript migrations).

### Building and Installing the CLI

Clone the repository and install the binary:

```bash
# Clone the repository
git clone https://github.com/mohammedrefaat/gograft.git
cd gograft

# Install into your $GOPATH/bin (ensure $GOPATH/bin is in your PATH)
go install ./cmd/gograft

# Verify the CLI installation
gograft version
# Output: gograft 0.2.2 (profile: full, jobs: 8)
```

Alternatively, build a standalone binary locally:

```bash
go build -o gograft ./cmd/gograft
```

### Verifying Your Environment (`doctor`)

To check the operational readiness of your current machine and workspace:

```bash
gograft doctor
```

`doctor` executes automated pre-flight checks:
- Verifies `.gograft/` directory integrity.
- Confirms `.gograft/local/` is ignored by `.gitignore` (protecting temporary agent leases from accidental commit).
- Scans `.gograft/cases/` to ensure no raw secrets leaked past the in-memory redactor.
- Evaluates sandbox availability and OS isolation capabilities.

---

## 3. Core Concepts & Mental Model

### The 10-State Unit Lifecycle

Every migration unit tracks through a deterministic state machine managed server-side:

```
Planned ──► Recorded ──► Ready ──► In Progress ──► Verified ──► Shadow ──► Approved ──► Cutover ──► Completed
                                         │
                                         └──► Blocked (Human intervention required)
```

| Lifecycle State | Description & Requirements |
| :--- | :--- |
| **`Planned`** | Unit identified in the dependency graph, assigned to a wave, risks scored. |
| **`Recorded`** | Behavioral test cases recorded from original application with secrets redacted. |
| **`Ready`** | All upstream dependencies are either `Verified` or fronted by the legacy system. |
| **`In Progress`** | Actively claimed by a developer or AI agent holding a time-bounded lease. |
| **`Verified`** | Ported Go code passes compilation, test suite, and 100% case replay with evidence tied to a git commit. |
| **`Shadow`** | Ported unit running asynchronously alongside original on live traffic (read-only/idempotent). |
| **`Approved`** | Human engineer has reviewed scorecard and diffs, signing off via CLI. |
| **`Cutover`** | Production traffic routed to modern Go unit; fallback path active and monitored. |
| **`Completed`** | Legacy bridge lifted, fallback traffic confirmed zero, final clean build validated. |
| **`Blocked`** | Migration paused due to an architectural question, unresolvable mismatch, or dependency barrier. |

### Durable State vs. Local Leases

`gograft` cleanly partitions repository-tracked assets from ephemeral local state:

- **Tracked in Git (`.gograft/`):**
  - `manifest.json`: List of all units, source language, waves, and schema version.
  - `units/<unit-id>.json`: Durable state and history for each unit.
  - `cases/<unit-id>.jsonl`: Redacted, sanitized behavioral test fixtures.
  - `rules.json`: Auto-detected volatility rules (UUID, timestamp, random string normalizers).
  - `evidence/`: Cryptographically signed or commit-tied verification reports and scorecards.
- **Gitignored (`.gograft/local/`):**
  - Ephemeral locks (`.lock`) preventing concurrent file mutations.
  - Active agent leases (`leases/<unit-id>.json`) granting temporary ownership to an actor.

### Dependency Waves & Topological Planning

Migration occurs in **topological waves** calculated from the call graph:
- **Wave 0 (Leaves):** Utility libraries, data structures, pure domain logic, health check endpoints.
- **Wave 1 (Intermediate):** Authentication handlers, database access layers, transformation pipelines.
- **Wave 2+ (Entrypoints):** Top-level HTTP routes, CLI command parsers, gRPC services.

Units within the same wave can be ported simultaneously in parallel lanes.

### Evidence Profiles (`replay` vs. `full`)

`gograft` supports two verification profiles:
- **`replay` Profile (`profile_version: "1.2.0"`):** Requires 100% pass rate on all recorded behavioral fixtures (`replay`), recorded under evidence schema `v2` (`profile_version: "1.2.0"`, non-empty `profile_checks`).
- **`full` Profile (Default, `profile_version: "1.2.0"`):** Enforces behavioral replay **plus** the complete quality gate, recorded under evidence schema `v2` (`profile_version: "1.2.0"`). Both `replay` and `full` enforce `profile_version: "1.2.0"` in `mark_verified`, `promote`, and `lift`.

> [!WARNING]
> **Re-verification required after upgrading to `v0.2.2`:** All CLI units already at `Verified`, `Shadow`, `Approved`, or `Cutover` under pre-`"1.2.0"` evidence MUST re-run `gograft gate` (or `gograft verify`) before `promote` or `lift`. Any pre-fix unit carrying `metadata.kind = "hotpath"` produced by `gograft go` must be treated as unverified, reset, and re-verified.

| Check | `AllChecks()` (Default Gate) | `replay` Profile | `full` Profile (`FullProfileChecks()`) |
| :--- | :---: | :---: | :---: |
| `build` (`go build`) | Yes | — | Required |
| `format` (`gofmt -l`) | Yes | — | Required |
| `vet` (`go vet`) | Yes | — | Required |
| `staticcheck` | Yes | — | Required |
| `golangci-lint` | Yes | — | — |
| `race` (`go test -race`) | Yes | — | Required |
| `govulncheck` | Yes | — | Required |
| `replay` | — | Required | Required |
| `error_paths` | — | — | Required |
| `api_compat` | — | — | Required |

> [!NOTE]
> Staged security rollout (ADR-008): `security` is **advisory** in v0.2.0 (opt-in `--security=enforce` / `--security=strict`) and promoted to **required** in `full` in v0.3.0 (with an accompanying evidence schema bump).

### The Human-Only Control Boundary

To ensure safe operation when collaborating with autonomous AI agents:
- **AI Agents can execute (15 MCP tools):** `status`, `claim_unit`, `inspect_unit`, `record_cases`, `verify_diff`, `run_gate`, `mark_verified`, `handoff`, `analyze`, `profile`, `bridge`, `hotpath`, `fuzz_bench`, `shadow_status`, `audit_code`.
- **Only Humans can execute (CLI-only):**
  - `gograft approve`
  - `gograft promote`
  - `gograft lift`
  - `gograft cutover`
  - `gograft shadow`
  - Routing mutations and kill-switch overrides

This boundary is hard-coded into the MCP server architecture.

---

## 4. CLI Command Reference

### Standard Exit Codes

All `gograft` CLI commands adhere to consistent UNIX exit code conventions:

| Exit Code | Name | Description |
| :---: | :--- | :--- |
| **`0`** | `ExitSuccess` | Command succeeded; all gate checks passed; zero diff mismatches detected. |
| **`1`** | `ExitCheckFailed` | Quality gate failure; behavioral diff mismatches found; doctor checks failed. |
| **`2`** | `ExitUsageError` | Invalid command syntax, unrecognized flags, or missing required arguments. |
| **`3`** | `ExitInternalError` | Internal system error, unhandled I/O exception, or corrupted repository state. |

---

### `gograft init` & `modernize`

Initializes a migration workspace inside the target project directory.

```bash
# Syntax:
gograft init [--source <lang>] [--name <project-name>] [directory]
gograft modernize [directory]  # Shorthand for --source=go
```

**Flags:**
- `--source, -s <string>`: Source language (`go`, `python`, `typescript`, `javascript`, `ruby`). Default: `go`.
- `--name, -n <string>`: Name of the project (defaults to directory basename).
- `--profile, -p <string>`: Evidence profile (`full` or `replay`). Default: `full`.

**Example:**
```bash
gograft init --source=python --name=payment-service ./services/payment
```

For Go-to-Go modernizations, `init` automatically establishes the two-tier layout:
- `legacy/`: Preserved original implementation.
- `modern/`: Target workspace for modernized Go code.

---

### `gograft status`

Displays the current migration progress, dependency waves, unit states, active leases, and potential blockers.

```bash
gograft status [--dir <path>]
```

**Example Output:**
```text
Workspace: payment-service (schemas: v1)
Overall Progress: 3/8 units completed (37%)

Wave 0:
  [Completed] unit-crypto        (dependencies: none, risk: low)
  [Verified]  unit-currency-conv (dependencies: none, risk: low)
  [Ready]     unit-card-token    (dependencies: none, risk: medium)

Wave 1:
  [Planned]   unit-charge-flow   (dependencies: [unit-card-token], risk: high)
```

---

### `gograft doctor`

Runs diagnostic inspections against the workspace to guarantee safety, rule hygiene, and lease sanity.

```bash
gograft doctor [--dir <path>]
```

**Checks Performed:**
1. Verifies schema compliance of `manifest.json`.
2. Validates that `.gograft/local/` is properly ignored in `.gitignore`.
3. Scans all `.jsonl` fixtures for leaked secrets (e.g., unmasked JWTs, AWS credentials, private keys).
4. Tests OS sandbox isolation backend readiness.

---

### `gograft analyze`

Scans and analyzes project source code to construct an AST-backed dependency graph, organize units into topological migration waves, score complexity and risk, and catalog bounded migration units.

```bash
gograft analyze [directory] [--source <go|python|typescript|javascript|ruby>] [--json] [--output <file>]
```

**Flags:**
- `directory`: Path to source project directory (Default: `.`).
- `--source, -s <string>`: Source language adapter (`go`, `python`, `typescript`, `javascript`, `ruby`). Default: `go`.
- `--json`: Output analysis results formatted as structured JSON.
- `--output, -o <file>`: Write results to a file instead of standard output.

**Example:**
```bash
# Analyze a Python service and output JSON report
gograft analyze ./services/auth --source python --json --output analysis.json

# Analyze current Go project
gograft analyze . --source go
```

**Exit Codes:**
- `0`: Analysis completed successfully.
- `2`: Invalid CLI syntax or unsupported language adapter.
- `3`: Source parsing or AST inspection failed.

---

### `gograft record`

Executes the original application in a sandboxed environment, detects volatile fields via dual-run execution, applies fail-closed redaction, and saves sanitized JSONL fixtures.

```bash
gograft record --unit <unit-id> [--cmd <command>] [--url <http-url>] [--curl <curl-cmd>] [--kind <category>]
```

**Flags:**
- `--unit, -u <string>`: Target unit identifier (*required*).
- `--cmd, -c <string>`: CLI command to execute and record.
- `--url <string>`: Target HTTP endpoint to query and record.
- `--curl <string>`: Full curl command string to ingest.
- `--kind, -k <string>`: Case kind: `happy`, `edge`, `trap`, `fuzz`, or `captured` (Default: `happy`).
- `--dir <string>`: Path to workspace root (Default: `.`).

**Example:**
```bash
# Record CLI behavior
gograft record --unit unit-calc --cmd "./legacy-calc --sum 10 20" --kind happy

# Record HTTP behavior
gograft record --unit unit-user-api --url "http://localhost:8080/api/v1/users/42" --kind happy
```

---

### `gograft replay`

Performs concurrent, deterministic replay of all recorded test cases against the ported Go binary or HTTP service.

```bash
gograft replay --unit <unit-id> --target <binary-or-url> [--jobs <N>] [--mode <comparator-mode>] [--case <case-id>]
```

**Flags:**
- `--unit, -u <string>`: Unit ID to replay (*required*).
- `--target, -t <string>`: Path to ported Go executable or base URL of running Go service (*required*).
- `--jobs, -j <int>`: Number of parallel worker goroutines (Default: `runtime.NumCPU()`).
- `--mode, -m <string>`: Comparator mode: `exact`, `structural_json`, `numeric_tolerance`, `http_contract`, `regex`. When omitted, HTTP cases default to `http_contract` and CLI cases compare `stdout`, exact `stderr`, and `exit_code`. No `--mode` override ignores a CLI `exit_code` mismatch.
- `--case <string>`: Replay and debug a single case ID.

**Example:**
```bash
gograft replay --unit unit-calc --target ./bin/modern-calc --jobs 4
```

---

### `gograft diff`

Replays recorded behavioral cases against the target Go port or running service, running differential comparison to detect output mismatches, field-level discrepancies, and exit code drifts.

```bash
gograft diff --unit <unit-id> --target <binary-or-url> [--mode <comparator-mode>] [--jobs <N>] [--case <case-id>] [--json]
```

**Flags:**
- `--unit, -u <string>`: Unit ID to compare (*required*).
- `--target, -t <string>`: Ported Go executable or HTTP service base URL (*required*).
- `--mode, -m <string>`: Comparator mode: `exact`, `structural_json`, `numeric_tolerance`, `http_contract`, `regex`. When omitted, HTTP cases default to `http_contract` and CLI cases compare `stdout`, exact `stderr`, and `exit_code`. No `--mode` override ignores a CLI `exit_code` mismatch.
- `--jobs, -j <int>`: Parallel worker goroutines (Default: `runtime.NumCPU()`).
- `--case, -c <string>`: Replay only a specific case ID for pinpoint debugging.
- `--json`: Output differential comparison results as JSON.
- `--dir, -d <string>`: Workspace directory (Default: `.`).

> [!NOTE]
> `gograft diff` fails closed when `0/0` cases are loaded or evaluated.

**Example:**
```bash
# Compare ported currency service against recorded cases
gograft diff --unit pkg/currency --target http://localhost:8080 --mode structural_json

# Run diff on a specific case with JSON output
gograft diff --unit pkg/calc --target ./bin/modern-calc --case case_001 --json
```

**Exit Codes:**
- `0`: All recorded test cases matched the target output perfectly (0 mismatches).
- `1`: Behavioral diff detected one or more output mismatches (or `0/0` cases evaluated).
- `2`: Invalid flag arguments or missing required `--unit`/`--target`.
- `3`: Target execution error or failed case loading.

---

### Current Status of `fuzz`, `bench`, `profile`, `go` & `origrunner` (`v0.2.2`)

In `v0.2.2`, verification commands enforce real execution via `internal/origrunner/` (ADR-011) and fail closed instead of returning placeholder or unmeasured results (ADR-010):

- **`gograft fuzz`:** Requires `--target`. Sends the exact same mutated input to both original (`unit.original` or `--original-cmd` / `--original-url` / `--original-cwd` / `--env-allow` / `--allow-network`) and target. Counts execution/timeout/comparison errors on either side as failures, fails closed on `0/0` comparisons or missing original specs, and supports `--promote-findings` storing redacted real **original** output.
- **`gograft bench`:** Requires `--target`. When the unit has a recorded `original` spec (or `--original-cmd` / `--original-url` / `--original-cwd` / `--env-allow` / `--allow-network` is passed), benchmarks **both** original and Go targets over all recorded cases on the same transport and reports measured `original.mean_ns / go.mean_ns` speedup. Otherwise runs in measured Go-only mode (no estimated original timing or speedup ratio).
- **`gograft profile`:** Runs real Python `cProfile` (`pstats`), Node.js `--cpu-prof` (V8 `.cpuprofile`), and Go `pprof` profiling using `--cmd`, `--language`, `--cwd`, `--timeout`, `--profile-file` (Go only), or `unit.original`. Fails closed when missing, HTTP, or unsupported.
- **`gograft go` (and MCP `hotpath`):** Requires an existing unit and non-empty recorded cases (no invented cases), updates unit state strictly via `store.Transition`, and returns `not supported` on unimplemented pipeline steps while naming the real CLI command to run (`gograft replay`, `gograft fuzz`, `gograft bench`, `gograft gate`, `gograft shadow`). `EnableShadow` stops before shadow activation (fail-closed) — run `gograft shadow` separately.

---

### `gograft gate`

Executes the formal quality gate against a unit's ported Go implementation. Enforces compilation (`go build`), static analysis (`go vet`, `staticcheck`), concurrency hygiene (`go test -race`), vulnerability scanning (`govulncheck`), behavioral replay, error path parity, and API signature compatibility.

```bash
gograft gate --unit <unit-id> [--profile <replay|full>] [--allow-missing-tools] [--scorecard] [--json]
```

**Flags:**
- `--unit, -u <string>`: Target unit identifier (*required*).
- `--profile, -p <string>`: Evidence profile (`replay` or `full`). Default: `full`.
- `--allow-missing-tools`: Best-effort mode that skips optional linters (`staticcheck`, `govulncheck`) if not installed on the host while enforcing mandatory checks.
- `--scorecard, -s`: Render visual ASCII scorecard table with weighted scores.
- `--json`: Output gate report and check results in structured JSON.
- `--dir, -d <string>`: Workspace directory (Default: `.`).

**Example:**
```bash
# Run full quality gate with scorecard display
gograft gate --unit pkg/fraud --profile full --scorecard

# Run replay-only gate in lightweight CI environment
gograft gate --unit pkg/fraud --profile replay --allow-missing-tools --json
```

**Exit Codes:**
- `0`: Quality gate passed; all required checks clean and evidence persisted.
- `1`: One or more gate checks failed.
- `2`: Invalid profile or unrecognized flags.
- `3`: Build or runner execution failure.

---

### `gograft shadow`

Manages non-blocking production traffic mirroring (shadow mode) between legacy and modern Go units to validate real-world equivalence and latency before cutover.

```bash
gograft shadow <start|status|stop> --unit <unit-id> [--port <N>] [--sample-rate <float>] [--json]
```

**Subcommands:**
- `start`: Launches the asynchronous shadow proxy, mirroring incoming requests to both systems.
- `status`: Displays live traffic volume, mirror latency, and real-time mismatch counters.
- `stop`: Gracefully terminates shadow mirroring for the unit.

**Flags:**
- `--unit, -u <string>`: Unit ID to shadow (*required*).
- `--port, -p <int>`: Port for the shadow proxy listener (Default: `8080`).
- `--sample-rate, -r <float>`: Sampling rate between `0.0` and `1.0` (Default: `1.0` / 100%).
- `--json`: Output status or result in structured JSON.
- `--dir, -d <string>`: Workspace directory (Default: `.`).

**Example:**
```bash
# Start shadow mode on port 8080 with 50% sample rate
gograft shadow start --unit pkg/pricing --port 8080 --sample-rate 0.5

# Inspect active shadow statistics
gograft shadow status --unit pkg/pricing --json

# Stop shadow mode
gograft shadow stop --unit pkg/pricing
```

**Exit Codes:**
- `0`: Shadow operation completed successfully.
- `1`: Shadow verification detected active mismatches.
- `2`: Invalid subcommand or arguments.
- `3`: Port collision or internal daemon failure.

---

### `gograft cutover`

Plans and executes progressive strangler traffic switching, monitors canary routing, and controls the emergency kill-switch.

```bash
gograft cutover <plan|status|kill> --unit <unit-id> [--json]
```

**Subcommands:**
- `plan`: Generates a stepped cutover schedule (e.g. 5% -> 25% -> 100%) and verifies rollback readiness.
- `status`: Displays current routing split percentage, fallback error rates, and canary health.
- `kill`: Activates the emergency kill-switch, immediately reverting 100% of traffic back to the legacy original without code redeployment.

**Flags:**
- `--unit, -u <string>`: Target unit identifier (*required*).
- `--json`: Output cutover data in structured JSON format.
- `--dir, -d <string>`: Workspace directory (Default: `.`).

> [!CAUTION]
> **Rule R-1 Enforcement: Cutover Never Performs Lift.**
> The `cutover` command is strictly restricted to traffic routing and emergency kill-switch controls. It is architecturally prevented from calling `internal/lift` or deleting legacy code. Code retirement is exclusively governed by `gograft lift` under explicit human sign-off.

**Example:**
```bash
# Generate canary cutover plan
gograft cutover plan --unit pkg/billing

# Check active routing and fallback error rates
gograft cutover status --unit pkg/billing

# Emergency: trip kill-switch to revert to legacy implementation
gograft cutover kill --unit pkg/billing
```

**Exit Codes:**
- `0`: Cutover plan or status succeeded; kill switch successfully engaged.
- `1`: Cutover validation failed (e.g., canary health check failure).
- `2`: Invalid subcommand or missing `--unit`.
- `3`: Routing reconfiguration error.

---

### `gograft verify`

Executes complete behavioral replay, verifies quality gates against a clean working tree and real Git `HEAD` SHA (`internal/gitutil`, F9), stores commit-tied `profile_version: "1.2.0"` evidence in `.gograft/evidence/`, and advances the unit state to `Verified`.

```bash
gograft verify <unit-id> --target <binary-or-url> [--profile <replay|full>] [--actor <name>]
```

**Flags:**
- `--target, -t <string>`: Ported Go executable or HTTP service URL (*required*).
- `--profile, -p <string>`: Evidence profile (`replay` or `full`). Default: `full`.
- `--actor <string>`: Identity of developer or agent performing verification (Default: `agent`).

**Example:**
```bash
gograft verify unit-calc --target ./bin/modern-calc --profile full
```

---

### `gograft approve`

Records human engineering sign-off. This command enforces valid `profile_version: "1.2.0"` evidence matching the current Git `HEAD` commit SHA (P1.6) and transitions a unit from `Verified` (or `Shadow`) to `Approved`.

```bash
gograft approve <unit-id> [--skip-shadow] [--actor <engineer-name>]
```

> [!NOTE]
> This command is strictly CLI-only and cannot be invoked by AI agents via MCP.

---

### `gograft promote`

Promotes a unit to `Cutover` status by updating front door routing rules, testing the emergency kill-switch, and routing live traffic to the modern Go implementation.

```bash
gograft promote <unit-id> [--actor <engineer-name>]
```

---

### `gograft lift`

The final step of the strangler migration: safely eliminates fallback wrappers, removes legacy bridges, confirms that zero traffic falls back to the original, and validates a clean standalone build.

```bash
gograft lift [<unit-id>] [--target <binary-or-url>] [--mode <mode>] [--skip-build] [--profile <replay|full>]
```

In `v0.2.2`, `lift` requires a replay runner (`--target`) and re-verifies recorded cases inside an isolated copy (F8), rejecting stale pre-`"1.2.0"` evidence or mismatches before retiring legacy bridges. If `<unit-id>` is omitted, `lift` retires all units currently in `Cutover` state.

---

### `gograft migrate`

Upgrades `.gograft/` workspace metadata from legacy alpha schemas (`v1alpha1`) to stable `v1`.

```bash
gograft migrate [--dir <path>]
```

---

### `gograft template` & `setup`

Renders optimized AI coding agent instruction files tailored specifically to the project and `gograft` workflow.

```bash
gograft template [--agent <claude|cursor|codex|gemini|all>] [--dir <path>] [--skills]
```

**Supported Targets:**
- `claude`: Generates `CLAUDE.md`.
- `cursor`: Generates `.cursorrules`.
- `codex`: Generates `AGENTS.md`.
- `gemini`: Generates `GEMINI.md`.
- `--skills`: Writes `.gograft/skills.md` containing operational guidance for AI assistants.

---

### `gograft mcp`

Starts the built-in Model Context Protocol (MCP) server over `stdio`, allowing coding agents (Claude Desktop, Cursor, Gemini CLI, etc.) to securely drive the migration.

```bash
gograft mcp
```

---

## 5. End-to-End Migration Tutorials

### Tutorial A: Go-to-Go Modernization

Modernizing an older Go codebase (e.g., upgrading from legacy Go 1.14 package layouts or global-variable monoliths to modular Go 1.27.5+ packages).

#### Step 1: Initialize Modernization
```bash
cd /workspace/legacy-go-service
gograft modernize .
```
`gograft` creates `legacy/` (holding the unmodified code) and sets up `modern/` for your new implementation.

#### Step 2: Check Waves & Status
```bash
gograft status
```
Identify Wave 0 units (e.g., `config-parser`, `token-validator`).

#### Step 3: Record Baseline Behavior
```bash
gograft record --unit token-validator --cmd "./legacy/bin/service --validate-token eyJhbGciOi..."
```

#### Step 4: Implement Modern Go Code
Write idiomatic, decoupled code in `modern/token/token.go`:
```go
package token

import "errors"

func Validate(tok string) (bool, error) {
    if len(tok) == 0 {
        return false, errors.New("empty token")
    }
    // Modernized validation logic...
    return true, nil
}
```

Build the modern binary:
```bash
go build -o ./bin/modern-token ./modern/token/cmd/main.go
```

#### Step 5: Replay & Verify
```bash
gograft replay --unit token-validator --target ./bin/modern-token
gograft verify token-validator --target ./bin/modern-token --profile full
```

#### Step 6: Human Approval & Cutover
```bash
gograft approve token-validator --skip-shadow --notes "Unit tests and replay pass 100%"
gograft promote token-validator
```

---

### Tutorial B: Python Service Migration

Migrating a Python microservice (e.g., Flask or FastAPI) to high-performance Go.

#### Step 1: Initialize Python Workspace
```bash
gograft init --source=python --name=order-service /path/to/python-app
cd /path/to/python-app
```

#### Step 2: Record HTTP Traffic from Python Service
Ensure the Python service is running locally on port `5000`:
```bash
# Record standard order creation
gograft record \
  --unit unit-create-order \
  --url "http://localhost:5000/orders" \
  --kind happy

# Record invalid payload (trap/edge case)
gograft record \
  --unit unit-create-order \
  --curl "curl -X POST http://localhost:5000/orders -H 'Content-Type: application/json' -d '{\"items\": []}'" \
  --kind trap
```

#### Step 3: Implement in Modern Go
Create `main.go` using standard library `net/http`:
```go
package main

import (
    "encoding/json"
    "net/http"
)

type OrderRequest struct {
    Items []string `json:"items"`
}

func orderHandler(w http.ResponseWriter, r *http.Request) {
    if r.Method != http.MethodPost {
        w.WriteHeader(http.StatusMethodNotAllowed)
        return
    }
    var req OrderRequest
    if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Items) == 0 {
        w.WriteHeader(http.StatusBadRequest)
        json.NewEncoder(w).Encode(map[string]string{"error": "invalid items"})
        return
    }
    w.Header().Set("Content-Type", "application/json")
    w.WriteHeader(http.StatusCreated)
    json.NewEncoder(w).Encode(map[string]string{"status": "created"})
}

func main() {
    http.HandleFunc("/orders", orderHandler)
    http.ListenAndServe(":8080", nil)
}
```

#### Step 4: Verify Against Python Baseline
Start the Go service on port `8080` and run verification:
```bash
gograft verify unit-create-order --target "http://localhost:8080" --profile replay
```

---

### Tutorial C: TypeScript / Node.js CLI Migration

Migrating a Node.js CLI tool to a single compiled Go binary.

#### Step 1: Initialize Workspace
```bash
gograft init --source=typescript --name=csv-tool /path/to/node-cli
```

#### Step 2: Record Existing CLI Behavior
```bash
gograft record --unit unit-transform --cmd "node dist/cli.js transform --input data.csv --delimiter comma"
```

#### Step 3: Implement Go Replacement
Develop the Go CLI using standard flags or subcommands, compile to `./bin/csv-tool`, and replay:
```bash
gograft replay --unit unit-transform --target ./bin/csv-tool
gograft verify unit-transform --target ./bin/csv-tool --profile full
```

---

## 6. Working with Autonomous AI Agents & MCP

### Configuring the MCP Server

`gograft` exposes a standard [Model Context Protocol](https://modelcontextprotocol.io/) server over `stdio`. Run `gograft setup --tool all --yes` to register it automatically for Claude Code, Codex, Cursor, Gemini, and OpenCode (use `--dry-run` to preview), or configure your MCP client manually:

**Example: `claude_desktop_config.json` / Cursor MCP Settings:**
```json
{
  "mcpServers": {
    "gograft": {
      "command": "gograft",
      "args": ["mcp"],
      "env": {
        "PATH": "/usr/local/go/bin:/usr/bin:/bin"
      }
    }
  }
}
```

### The 15 MCP Tools

The `gograft mcp` server provides 15 tightly scoped tools (see also [STATUS.md](../STATUS.md)):

| MCP Tool | Description | Inputs |
| :--- | :--- | :--- |
| `status` | Query migration state, dependency waves, and blockers. | `dir` (optional) |
| `claim_unit` | Acquire a time-bounded lease on a `Ready` unit. | `unit_id`, `actor`, `ttl_seconds` |
| `inspect_unit` | View original code files (Go, Python, TS, JS, Ruby), sample cases, and semantic traps. | `unit_id` |
| `record_cases` | Run original code in the sandbox to generate cases. To choose a different classification, use `gograft record --kind` in the CLI. | `unit_id`, `command`, `url` |
| `verify_diff` | Build Go target, replay cases, return diffs on mismatch. | `unit_id`, `target`, `mode` |
| `run_gate` | Run the full Quality Gate pipeline (`build`, `format`, `vet`, `staticcheck`, `race`, `govulncheck`, `replay`, `error_paths`, `api_compat`) and create v2 evidence (`profile_version: "1.2.0"`). | `unit_id`, `target`, `profile` |
| `mark_verified` | Transition unit to `Verified` (fail-closed; requires valid v2 evidence with `profile_version: "1.2.0"` for current Git commit). | `unit_id`, `commit_sha` |
| `handoff` | Write `HANDOFF.md` documenting session accomplishments. | `unit_id`, `summary`, `next_steps` |
| `analyze` | Analyze codebase dependencies and view topological migration wave ordering (read-only). | `source`, `dir` |
| `profile` | Profile legacy execution (real Python `cProfile`, Node `--cpu-prof`, Go `pprof`; fails closed when missing/unsupported). | `unit_id`, `cmd`, `dir` |
| `bridge` | Scaffold strangler sidecar bridge, manifest, and client wrappers. | `unit_id`, `source`, `dir` |
| `hotpath` | Execute guided hot-path pipeline up to the human boundary; fails closed on missing unit/cases, unimplemented steps, and `EnableShadow` (run `gograft shadow` separately). | `unit_id`, `dir` |
| `fuzz_bench` | Run differential fuzzing (`fuzz`, real original vs target) or benchmarking (`bench`, dual-side when original spec exists or Go-only); requires `target` and propagates errors. | `unit_id`, `mode`, `target` |
| `shadow_status` | Inspect front-door shadow mode execution metrics, request counts, and real `.gograft/reports/shadow_mismatches.jsonl` counts (read-only, `A-10`). | `unit_id`, `dir` |
| `audit_code` | Run Go security audit rules (read-only) and return sanitized findings for a unit or directory. | `unit_id`, `dir` |

### Agent Operating Loop

When an AI agent engages with `gograft`, it follows this mandatory loop:

```mermaid
flowchart TD
    A["1. status"] --> B["2. claim_unit"]
    B --> C["3. inspect_unit"]
    C --> D["4. Write Go Code"]
    D --> E["5. verify_diff"]
    E -->|Diffs / Mismatch| D
    E -->|PASS (0 Diffs)| F["6. run_gate"]
    F -->|Gate Failure| D
    F -->|All Checks Pass| G["7. mark_verified"]
    G --> H["8. handoff"]
```

### Prompt Injection Defenses & Fail-Safe Controls

1. **Output Sanitization:** Strings returned through MCP are truncated and stripped of dangerous terminal control characters.
2. **Data Boundary Delimiters:** Code inspected by agents is wrapped in unambiguous XML boundaries (`<observed_source>`, `<untrusted_input>`).
3. **Hard Ceiling on Agent Actions:** AI agents can never mark a unit `Approved`, `Cutover`, or `Completed`. A human operator must execute those commands on the CLI.

---

## 7. Safety, Redaction & Sandboxing

### Fail-Closed In-Memory Redaction

`gograft` enforces strict zero-leakage credential redaction:
- **Format-Preserving Substitution:** Credit card numbers, JWTs, UUIDs, and API tokens are replaced with synthetic, validly formatted test tokens **before** any case data touches disk.
- **Fail-Closed Guarantee:** If a payload contains an ambiguous secret token that cannot be safely redacted, recording or report writing is aborted immediately without writing unredacted bytes.
- **Reports & Terminal Output (`v0.2.2`):** Replay, diff, and fuzz engines compare raw values in memory, then route all report writes (`.gograft/reports/`, `SaveMismatchCase`, `SaveScorecard`) and terminal/CI mismatch output through a shared fail-closed redacting writer in `internal/redactor/`. `gograft init` adds `.gograft/reports/` to `.gitignore` alongside `.gograft/local/`. Redaction also covers `Input.Files`, `ExpectedOutput.ErrorMessage`, `Effects` / `ExpectedOutput.Effects`, `map[string]string`, `[]string`, `[]byte`, and single-line JSON-escaped PEM blocks (`A-07`–`A-09`).

```json
// Example: Original captured header
"Authorization": "Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.s3cr3t..."

// Redacted JSONL case stored on disk
"Authorization": "Bearer [REDACTED_JWT_TOKEN_0001]"
```

### Dual-Run Volatility Detection & Normalization

To eliminate false positive diffs caused by non-deterministic fields:
1. `record` runs the legacy application **twice** with identical inputs.
2. Any field that changes between runs (timestamps, ephemeral PIDs, random request IDs) is automatically marked `volatile`.
3. Auto-detected regex rules are stored in `.gograft/rules.json` and masked during differential replay.

### Execution Sandboxing & Isolation Tiers

- **Tier 1 (Linux):** Namespaces (`CLONE_NEWNET`, `CLONE_NEWNS`, `CLONE_NEWPID`), `chroot` or pivot root, read-only file mounts, process memory caps. Network disabled by default.
- **Tier 2 (macOS / Windows):** Ephemeral isolated temporary workspaces, stripped environment variables (`env -i` allowlist), non-root execution, process tree timeouts.

---

## 8. Traffic Shadowing & Emergency Kill Switch

### Running in Shadow Mode

Before cutting over production traffic, `gograft` can mirror live requests asynchronously:

```bash
# Start front door in shadow mode
gograft shadow --unit unit-order-api --listen :80 --legacy http://localhost:5000 --modern http://localhost:8080
```

- **Idempotency Safeguard:** Shadow mode defaults to `GET` and `HEAD` requests only to prevent duplicate mutations.
- **Bounded Worker Pool:** Shadow replay occurs in a bounded worker pool. If the Go port is slow or stalls, shadow requests are dropped without impacting live client latency.

### Testing the Emergency Kill Switch

Before marking a unit `Cutover`, the promotion sequence validates the emergency kill switch:

```bash
# Emergency rollback via environment variable
export GOGRAFT_UNIT_unit_order_api=original

# Or global kill switch
export KILL_SWITCH=1
```

When active, 100% of traffic immediately bypasses the modern Go code and falls back to the legacy system.

### Final Strangler Lift

When all units are verified and production fallback metrics remain at zero:

```bash
gograft lift
```

`gograft lift`:
1. Strips all front-door proxies and fallback wrappers.
2. Promotes `modern/` to project root.
3. Archives `.gograft/` migration metadata.
4. Executes a full clean build and test verification.

---

## 9. Key Go Semantic Traps & Edge Cases

When rewriting code into Go, watch out for these subtle language-level semantic differences:

| Category | The Trap | Mitigation / Best Practice |
| :--- | :--- | :--- |
| **Empty Slices** | `nil` slice serializes to `null` in JSON; empty initialized slice serializes to `[]`. | Explicitly initialize: `items := make([]string, 0)` when JSON array output is required. |
| **HTML Escaping** | Go's standard `encoding/json` escapes `<`, `>`, and `&` to unicode entities (`\u0026`). | Use `json.NewEncoder` with `SetEscapeHTML(false)` if raw characters are expected. |
| **Map Key Order** | Go deliberately randomizes map iteration order; original languages may preserve insertion order. | Sort keys deterministically before serialization if consumers rely on stable ordering. |
| **Numeric Types** | JSON unmarshaling to `interface{}` defaults numbers to `float64`, losing `int64` precision. | Use `json.NewDecoder(r).UseNumber()` for high-precision integer payloads. |
| **String Slicing** | String indexing in Go operates on **bytes**, not Unicode code points (runes). | Convert to `[]rune(s)` before slicing multi-byte UTF-8 strings. |
| **Error Handling** | Go functions return errors explicitly; unhandled errors cause panics or silent failures. | Check `if err != nil` on every call; verify non-zero exit codes against recorded edge cases. |

---

## 10. Troubleshooting & FAQ

### Q: What if `gograft record` reports a secret detected in output?
**A:** The in-memory redactor will fail-closed to protect your repository. Add custom patterns or field designations to `.gograft/rules.json` or update your redaction configuration before re-running the record command.

### Q: Why does `verify` fail with "mismatch" when JSON output looks identical?
**A:** Check for whitespace differences, map key order, or numeric formatting. Ensure `--mode structural_json` is specified so that semantic equivalence is compared rather than raw byte strings.

### Q: Can an AI agent run `promote` or `approve`?
**A:** No. `approve`, `promote`, and `lift` are strictly human-in-the-loop CLI commands and are intentionally omitted from the MCP tool registry.

### Q: How do I run verification on Windows without Linux namespaces?
**A:** `gograft` automatically detects Windows and activates **Tier 2 Best-Effort Isolation**. For strict namespace and networking isolation on Windows, run `gograft` inside WSL2 (Windows Subsystem for Linux).

---

*For further architectural details, refer to the [Architecture & Implementation Plan](architecture.md) and [SECURITY.md](../SECURITY.md).*
