# ADR-011: Original Unit Runner & Storage Contract

* **Status:** Resolved
* **Date:** 2026-12-26
* **Deciders:** Mohammed Refaat / gograft core team
* **Consulted:** `docs/GO_ANYTHING_PARITY_AND_UPGRADE_PLAN.md` (Task P1.1, Findings F4–F6), ADR-001, ADR-002, ADR-008, amended ADR-009, ADR-010

---

## 1. Context & Problem Statement

ADR-010 ("measure or fail") stopped `bench`, differential `fuzz`, and `profile` from inventing baseline timings, comparing mutated inputs against stale expected outputs, or returning placeholder candidates. To replace those stubs in Phase 1 (Tasks P1.1, P1.2, P1.3, P1.8), `gograft` needs a single shared way to invoke the **original (legacy)** implementation of a unit.

Today:
- `cmd/gograft/record.go` accepts `--cmd`, `--url`, `--curl`, and `--from-tests`, executes the original during recording, and writes redacted cases to `.gograft/cases/<unit>.jsonl` — but **discards the original command / base URL / cwd / env-allowlist** (for `--url`, even the scheme and host are stripped down to `parsed.RequestURI()`).
- `schemas/v1/units.schema.json` is frozen with `"additionalProperties": false`, and `internal/migrate/migrate.go` validates `schema_version: "v1"` unit files against it while rejecting any `schema_version` other than `v1alpha1` or `v1`.
- `internal/state/store.go` (`Store.ListUnits`) walks `.gograft/units/` for **all** `*.json` files, so sidecar `*.original.json` files inside `.gograft/units/` would be misread as units.
- `cmd/gograft/record.go` runs CLI commands through `sandbox.New()` with no `EnvAllowlist` configured and runs HTTP requests directly via `http.Client` without loopback/opt-in enforcement.

This ADR defines where the original invocation spec is stored per unit, how it is captured safely, the security and sandbox contract for `internal/origrunner/`, backward compatibility for pre-ADR-011 units, and schema versioning.

---

## 2. Decision

### 2.1 Storage Location & Schema (`.gograft/units/<id>.json` + `schemas/v2/units.schema.json`)

Store the original invocation specification as an **optional `original` block on `.gograft/units/<id>.json`**, backed by a new `schemas/v2/units.schema.json` (`schema_version: "v2"`).

- **`schemas/v1/` remains strictly frozen and untouched** (no edits to `schemas/v1/units.schema.json` or any other `v1` file).
- Units without `original` remain valid `v1` (or `v1alpha1`) files — no forced migration.
- When `original` is written to a unit, `schema_version` is set to `"v2"` (via `adapterkit.SchemaVersionV2`) and the file validates against `schemas/v2/units.schema.json`.
- `.gograft/units/<id>.json` keeps all durable per-unit configuration in one PR-reviewable file (Execution Rule 1, ADR-002), avoids merge conflicts in `manifest.json`, and does not interfere with `Store.ListUnits()` walking `.gograft/units/*.json`.
- Downstream task T1 (provenance and staleness in Plan v2) reuses `unit.Original` directly without a second storage location.

#### Go Struct Types (`pkg/adapterkit/types.go`)

```go
// OriginalTransport identifies how the original unit implementation is invoked.
type OriginalTransport string

const (
	OriginalTransportCLI  OriginalTransport = "cli"
	OriginalTransportHTTP OriginalTransport = "http"
)

// OriginalSpec describes how to execute the original (legacy) implementation
// of a unit for baseline recording, differential fuzzing, benchmarking, and profiling.
// It never stores secret values — EnvAllowlist holds environment variable names only.
type OriginalSpec struct {
	Transport    OriginalTransport `json:"transport"`               // "cli" or "http"
	Cmd          []string          `json:"cmd,omitempty"`           // Required when transport == "cli"; argv slice (no shell string)
	BaseURL      string            `json:"base_url,omitempty"`      // Required when transport == "http"; scheme + host + optional base path
	Cwd          string            `json:"cwd,omitempty"`           // Optional working directory relative to workspace root (default ".")
	EnvAllowlist []string          `json:"env_allowlist,omitempty"` // Host env var NAMES allowed through sandbox (never KEY=VALUE)
	AllowNetwork bool              `json:"allow_network,omitempty"` // Explicit opt-in for outbound/non-loopback network (default false)
	TimeoutMS    int               `json:"timeout_ms,omitempty"`    // Optional per-run timeout in milliseconds (0 = runner default, 15000)
	RecordedAt   string            `json:"recorded_at,omitempty"`   // RFC 3339 timestamp when this spec was captured or updated
}
```

Add to `adapterkit.Unit`:

```go
Original *OriginalSpec `json:"original,omitempty"`
```

Add to `pkg/adapterkit/adapterkit.go`:

```go
SchemaIDUnitsV2 = "https://schemas.gograft.dev/v2/units.schema.json"
```

#### Field Constraints (`schemas/v2/units.schema.json` + validation in `state` / `origrunner`)

| Field | JSON Type | Constraints |
| :--- | :--- | :--- |
| `transport` | `string` (required) | Enum: `"cli"`, `"http"`. |
| `cmd` | `array` of `string` | Required and non-empty when `transport == "cli"`; forbidden/omitted for `"http"`. Stored as argv slice (parsed via `recorder.SplitTokens`), never executed via shell (`sh -c` / `cmd /c`). |
| `base_url` | `string` | Required when `transport == "http"`; forbidden/omitted for `"cli"`. Scheme must be `http` or `https`. Must not contain userinfo (`user:pass@`), query string (`?…`), or fragment (`#…`). |
| `cwd` | `string` | Optional, relative to workspace root (default `"."`). Reject absolute paths and `..` traversal escaping the workspace root. |
| `env_allowlist` | `array` of `string` | Optional. Variable **names** only — reject any entry containing `=` or empty strings. |
| `allow_network` | `boolean` | Optional, default `false`. Must be explicitly opted in. |
| `timeout_ms` | `integer` | Optional, `minimum: 0` (`0` = runner default `15000` ms). |
| `recorded_at` | `string` | Optional, `format: "date-time"` (RFC 3339 UTC). |

`schemas/v2/units.schema.json` mirrors `schemas/v1/units.schema.json` with `"schema_version": { "const": "v2" }`, the optional `"original"` object definition (`"additionalProperties": false`), and top-level `"additionalProperties": false`.

#### State Persistence Note (`internal/state/store.go` & `internal/migrate/migrate.go`)

- Add a focused helper `store.SetOriginalSpec(unitID string, spec *adapterkit.OriginalSpec) error` that acquires the unit file lock, validates `spec`, sets `u.Original = spec` and `u.SchemaVersion = adapterkit.SchemaVersionV2`, and writes atomically **without** altering `u.State` (all state transitions still go through `store.Transition`).
- Update `migrateJSONFile` in `internal/migrate/migrate.go` so existing `schema_version: "v2"` files are validated against `schemas.ValidateJSON(adapterkit.SchemaVersionV2, schemaFileName, data)` (when a v2 schema exists) and left untouched instead of returning `unsupported schema_version "v2"`.

---

### 2.2 Capture & Override Rules

1. **Captured explicitly during `gograft record`:**
   - `--cmd` / `-c`: splits with `recorder.SplitTokens` and saves `OriginalSpec{Transport: "cli", Cmd: tokens, Cwd: cwd, EnvAllowlist: envAllow, AllowNetwork: allowNet, RecordedAt: now}`.
   - `--url`: parses URL, extracts `scheme + "://" + host` (plus non-empty base path if appropriate — stripping query/fragment), rejects embedded userinfo, and saves `OriginalSpec{Transport: "http", BaseURL: baseURL, ...}`.
   - `--curl`: resolves the target URL via `resolveCurlTargetURL` and saves `OriginalSpec{Transport: "http", BaseURL: baseURL, ...}` using the same sanitization.
   - `--from-tests`: **does not** save `OriginalSpec` (the test runner invocation is not the unit's runtime command).
2. **Never inferred or hardcoded:**
   - `gograft` must never guess commands or URLs from `package.json`, `pyproject.toml`, `Dockerfile`, source ASTs, or hardcoded defaults.
3. **Never stores secrets (fail closed):**
   - `EnvAllowlist` stores environment variable **names** only — entries containing `=` are rejected.
   - `BaseURL` rejects embedded userinfo (`user:pass@`) and strips/rejects query strings and fragments.
   - Before saving `Cmd`, scan each token with `internal/redactor`; if a secret literal is detected, fail closed (refuse to persist `OriginalSpec` and tell the user to pass the secret via an env var name in `--env-allow`).
4. **Explicit per-command overrides:**
   - Commands that execute the original (`bench`, differential `fuzz`, `profile`) accept `--original-cmd <cmd>` and `--original-url <url>` (plus optional `--original-cwd`, `--env-allow`, `--allow-network`) to supply or override `OriginalSpec` for that run without rewriting `.gograft/units/<id>.json`.
   - CLI override flags take precedence over `unit.Original`.
5. **CLI case invocation rule:**
   - When executing a specific `adapterkit.Case` against a `cli` `OriginalSpec`, if `len(case.Input.Argv) > 0`:
     - Run `spec.Cmd[0]` with `case.Input.Argv[1:]` when `case.Input.Argv[0]` matches `spec.Cmd[0]` (or replace with the full mutated `case.Input.Argv` during fuzzing if the executable matches `spec.Cmd[0]`), so fixed prefix args are not duplicated.
   - When invoked with no case-specific argv (e.g., `profile` entry command), run `spec.Cmd[0]` with `spec.Cmd[1:]`.
6. **Updating an existing spec:**
   - Re-running `gograft record` with `--cmd` / `--url` / `--curl` replaces `unit.Original` with the new spec and updates `recorded_at`, printing a notice if the command or base URL changed.

---

### 2.3 Security & Sandbox Contract (`internal/origrunner/`)

Create a single shared package `internal/origrunner/` (internal only; never imported by `pkg/adapterkit/` per Execution Rule 8) consumed by `bench` (P1.2), differential `fuzz` (P1.3), and `profile` (P1.8).

#### CLI Execution (`transport == "cli"`)
- **Always** executes through `internal/sandbox.Runner` (default `sandbox.New()`; injectable via interface for unit tests).
- **No-network default:** `sandbox.Config.AllowNetwork = spec.AllowNetwork || opts.AllowNetwork` (default `false`).
- **Env allowlist:** passes `spec.EnvAllowlist` verbatim to `sandbox.Config.EnvAllowlist` (empty by default, stripping host environment variables except platform-required minimums like `SystemRoot` on Windows). Never passes `os.Environ()` wholesale.
- **Temp working copy:** `sandbox.Config.TempWorkingCopy = true` by default; resolves `spec.Cwd` relative to the workspace root and rejects paths escaping it.
- **Timeout & process-group kill:** uses `spec.TimeoutMS` (or `opts.Timeout`) defaulting to `15 * time.Second`, relying on `sandbox`'s process-group termination (`Setpgid` + `kill(-pid, SIGKILL)` on Linux/macOS; Job Object + `taskkill /F /T` on Windows).
- **Best-effort warning handling:** on Windows/macOS, `internal/sandbox` prepends `sandbox.BestEffortWarning + "\n"` to `stderr`. `origrunner` strips that exact leading banner from the returned `CaseOutput.Stderr` and exposes it via `RunResult.IsolationMode` and `RunResult.IsolationWarn` so callers can report the warning without causing false `stderr` mismatches against clean expected outputs.
- **Duration:** reports measured wall-clock duration from the execution (`res.Duration`).

#### HTTP Execution (`transport == "http"`)
- Rejects any scheme other than `http` or `https` and rejects embedded userinfo.
- **Loopback safety by default:** unless `AllowNetwork` is explicitly `true`, permits only loopback targets (`127.0.0.1`, `::1`, `localhost`) verified at dial time (blocking DNS rebinding to non-loopback IPs) and rejects redirects to non-loopback hosts. Non-loopback URLs fail closed with a clear message instructing the user to opt in with `--allow-network`.
- Enforces timeout via `context.WithTimeout` and `http.Client.Timeout`.
- Measures wall-clock duration around the request execution and full response body read.
- Does not spawn or manage background HTTP servers.

#### Output & Redaction Contract (ADR-010 §2.4)
- `origrunner.Run` returns **raw, unredacted** `*adapterkit.CaseOutput` plus measured `Duration` (and `IsolationMode`, `IsolationWarn`, `TimedOut`) **in memory**.
- Callers (`bench`, `fuzz`, `profile`) compare raw outputs in memory and route every persisted report, promoted case, mismatch artifact, and terminal/CI log line through `internal/redactor`'s shared fail-closed redacting writer.

#### Proposed Interface Sketch (`internal/origrunner/`)

```go
type RunOptions struct {
	WorkspaceRoot string
	AllowNetwork  bool          // Explicit per-run opt-in; OR'd with spec.AllowNetwork
	Timeout       time.Duration // Overrides spec.TimeoutMS if > 0; default 15s
}

type RunResult struct {
	Output        *adapterkit.CaseOutput // Raw output (unredacted in memory per ADR-010)
	Duration      time.Duration          // Measured wall-clock duration
	TimedOut      bool
	IsolationMode string // "namespaces", "bubblewrap", "best-effort", or "http-loopback" / "http"
	IsolationWarn string // Set in best-effort sandbox mode
}

type Runner interface {
	Run(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts RunOptions) (*RunResult, error)
}
```

---

### 2.4 Backward Compatibility & Fail-Closed Behavior

- Pre-ADR-011 units lack `original` (`unit.Original == nil`) and remain readable by `Store.GetUnit` and `Store.ListUnits`.
- Commands that **do not** invoke the original (`replay`, `diff`, `verify`, `gate`, `approve`, `promote`, `lift`) continue working unchanged on units without `original`.
- Commands that **require** the original (`bench` comparison, differential `fuzz`, `profile`) resolve the spec as:
  1. explicit CLI flag (`--original-cmd` / `--original-url`), else
  2. `unit.Original`.
- If neither is present, they **fail closed** with a non-zero exit code and no synthetic/placeholder output:
  > `unit "<id>" has no recorded original command or URL; re-run 'gograft record --unit <id> --cmd ...' (or '--url ...'), or pass --original-cmd / --original-url`
- Missing/invalid `OriginalSpec` fields (e.g., empty `cmd`, non-loopback `base_url` without `--allow-network`, secret detected in `cmd`, `=` in `env_allowlist`, escaping `cwd`) also fail closed before executing anything.

---

## 3. Alternatives Considered

### Alternative A: Untyped `unit.Metadata["original"]` inside `v1` units
- **Rejected:** Avoids adding `schemas/v2/units.schema.json`, but loses JSON Schema validation, Go type safety, and consistent field contracts across `record`, `origrunner`, `bench`, `fuzz`, `profile`, and future T1 provenance tracking.

### Alternative B: Sidecar file `.gograft/units/<id>.original.json`
- **Rejected:** `Store.ListUnits()` and `internal/migrate` walk `.gograft/units/` for all `*.json` files. A sidecar inside `units/` breaks unit enumeration and splits one unit's reviewable configuration across two files.

### Alternative C: Store per-unit commands in `.gograft/manifest.json`
- **Rejected:** `manifest.json` is workspace-level (units and dependency waves). Writing per-unit command config into it creates unnecessary merge conflicts across parallel unit branches (conflicts with ADR-002).

### Alternative D: Store `Cmd` as a shell command string
- **Rejected:** Passing raw strings to `sh -c` / `cmd /c` introduces shell-injection risk and cross-platform quoting drift. Storing an argv `[]string` passes directly to `sandbox.Config{Command, Args}`.

---

## 4. Consequences

### Positive
- One typed, schema-validated, PR-reviewable place (`.gograft/units/<id>.json` → `original`) for every command that needs to invoke the original.
- `schemas/v1/` stays strictly frozen; existing workspaces without `original` need zero migration.
- Secrets can never be silently saved into unit files, and `origrunner` enforces sandbox isolation and loopback-only HTTP by default.
- Unblocks P1.1 immediately with exact Go types, schema fields, and `origrunner` contract for P1.2, P1.3, P1.8, and T1.

### Negative / Neutral
- P1.1 must add `schemas/v2/units.schema.json` and teach `internal/migrate/migrate.go` to validate (not reject) `v2` unit files.
- Pre-ADR-011 units must re-run `gograft record --cmd ...` / `--url ...` (or pass `--original-cmd` / `--original-url`) before running `bench` comparison, differential `fuzz`, or `profile`.
- `gograft` does not spawn or supervise legacy HTTP servers; users keep the original HTTP service running locally (or opt into `--allow-network` for non-loopback targets).
