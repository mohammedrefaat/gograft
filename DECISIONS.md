# Architectural Decision Records (ADRs)

This document tracks architectural decisions for `gograft`. In accordance with **Execution Rule 6**, when an agent or contributor encounters an unsettled architectural question, they stop and record an ADR with a recommended decision rather than guessing.

---

## Foundational Pre-M0 Decisions

Prior to Milestone 0, key foundational design decisions were settled in the Architecture Plan (v3):

1. **License (Resolved):** Apache-2.0, chosen for its explicit patent grant, commercial compatibility, and permissive open-source terms.
2. **State Store (Resolved):** JSON and JSONL files with atomic writes (`temp file -> fsync -> rename`) under OS file locks, ensuring durable unit state is reviewable in pull requests.
3. **First Non-Go Adapter (Resolved):** Python, implementing subprocess and HTTP transports first.
4. **Go Modernization (Resolved):** Supported as a mode of the Go adapter (`gograft init --source=go`) with `gograft modernize` as an alias.

---

## ADR Index

| ADR | Title | Status | Date | Decision Summary | Document |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **ADR-001** | Restricted Execution Sandbox Backend | **Resolved** | 2026-11-19 | Use native Linux namespaces with `bubblewrap` fallback; best-effort isolation with explicit warning and env stripping on macOS/Windows. No mandatory container daemon. | [adr-001-sandbox-backend.md](docs/decisions/adr-001-sandbox-backend.md) |
| **ADR-002** | Cross-Machine Unit Claims and Coordination | **Resolved** | 2026-11-19 | Pull-request and branch ownership is sufficient through v1.0; local leases in `.gograft/local/` coordinate agents on a single machine; no shared claim service before v1.0. | [adr-002-cross-machine-claims.md](docs/decisions/adr-002-cross-machine-claims.md) |
| **ADR-005** | Hot-Path Sidecar Protocol & IPC Contract | **Resolved** | 2026-11-23 | Use out-of-process sidecar protocol over in-process FFI/CGO (avoids GIL deadlocks, signal collisions, fork hazards). Tier 1: length-prefixed stdio JSON-RPC 2.0; Tier 2: Unix socket/named pipe; Tier 3: gRPC. `bridge.yaml` manifest, precise JSON/Go type mapping, -32000..-32099 error codes, and strangler fallback via `GOGRAFT_BRIDGE=off`. | [adr-005-hotpath-sidecar-protocol.md](docs/decisions/adr-005-hotpath-sidecar-protocol.md) |
| **ADR-006** | Security Engine Scope, Finding Model, and Staged Enforcement | **Resolved** | 2026-12-20 | Shared `internal/audit/` engine (`go/packages` + `analysis/checker`) consumed by gate `security`, CLI `gograft audit`, and read-only MCP `audit_code`. Advisory in `v0.2.0` (`--security=enforce` opt-in), required in `v0.3.0`. Two-phase legacy secrets handling (S8a warn in `v0.2.0`, S8b redacted view in `v0.3.0`). No custom vuln DB, no `--fix` over MCP, no zero-FP claims. | [adr-006-security-engine-scope.md](docs/decisions/adr-006-security-engine-scope.md) |
| **ADR-007** | Canonical Owner Identity and Module Path Resolution | **Resolved** | 2026-11-24 | Establish `mohammedrefaat` as canonical GitHub owner and module path (`github.com/mohammedrefaat/gograft`), fix cosign regex, update all import paths and package manifests. | [adr-007-canonical-owner-identity.md](docs/decisions/adr-007-canonical-owner-identity.md) |
| **ADR-008** | Gate Profile Alignment and Staged Security Rollout | **Resolved** | 2026-11-25 | Staged rollout (Option C): v1.1.0 adds `staticcheck` to `full` + bumps evidence to `v2` (`profile_version: "1.1.0"`, fail-closed `mark_verified`); v1.2.0 adds `security` advisory; v1.3.0 makes `security` required. | [adr-008-gate-profile-staging.md](docs/decisions/adr-008-gate-profile-staging.md) |
| **ADR-009** | Release Versioning Strategy (v1.x Series) | **Resolved** | 2026-11-29 | Keep module path `github.com/mohammedrefaat/gograft` (no `/v2`); use `v1.x` product releases (`v1.1.0`, `v1.2.0`, `v1.3.0`), never reuse `v1.0.0`; keep `profile_version` and `schemas/v2` decoupled. | [adr-009-release-versioning-rebaseline.md](docs/decisions/adr-009-release-versioning-rebaseline.md) |

---

## Resolved ADR Summaries

### [ADR-001: Restricted Execution Sandbox Backend](docs/decisions/adr-001-sandbox-backend.md)
* **Status:** Resolved
* **Scope:** `internal/sandbox/` (Task T0.5)
* **Summary:**
  - **Context:** `gograft` executes original code during recording and differential fuzzing. Execution Rule 3 requires fail-closed isolation (no-network by default, environment allowlist, temp working copy, resource limits).
  - **Decision:** Tiered sandbox approach:
    1. *Linux:* Native Linux kernel namespaces (`unshare` via `syscall.SysProcAttr`) with `bubblewrap` (`bwrap`) fallback where user namespaces are restricted.
    2. *macOS & Windows:* Best-effort process runner using an environment allowlist, temporary directory isolation, timeout/process-group termination, and an explicit console warning (`[WARN] Sandbox running in best-effort mode...`). Proxy environment variables are directed to invalid sinks when `--allow-network` is not set.
    3. *Container Daemons:* Docker/Podman are not required for standard workflows, avoiding heavyweight dependencies and startup latency.

### [ADR-002: Cross-Machine Unit Claims and Coordination](docs/decisions/adr-002-cross-machine-claims.md)
* **Status:** Resolved
* **Scope:** `internal/state/` (Task T0.3), MCP `claim_unit` (Task T3.2)
* **Summary:**
  - **Context:** Migration units are tracked in `.gograft/units/<unit>.json`. Previous designs storing leases in git caused merge conflicts and stale locks.
  - **Decision:**
    1. *Single Machine:* Agents running on the same host coordinate via time-bounded leases (`owner`, `expires_at`) in `.gograft/local/` under OS file locks. Local leases are gitignored and automatically expire if an agent crashes.
    2. *Cross-Machine:* Standard Git workflow (branches and Pull Requests) is sufficient through v1.0. Branch naming (`unit/<unit-id>`) and PR ownership prevent conflicting claims without needing an external distributed lock service.
    3. *No External Service:* No centralized coordination server (Redis/etcd/API) will be built or required prior to v1.0, preserving offline-first and zero-infrastructure operation.

### [ADR-005: Hot-Path Sidecar Protocol & IPC Contract](docs/decisions/adr-005-hotpath-sidecar-protocol.md)
* **Status:** Resolved
* **Scope:** Task B1, Polyglot Strangulation (Python, Node.js/TypeScript, Ruby hosts calling ported Go units)
* **Summary:**
  - **Context:** Polyglot strangler migrations require invoking ported Go units from legacy runtimes. In-process FFI (C-Shared / CGO) causes GIL deadlocks, runtime signal collisions (`SIGURG`), unsafe multi-threaded `fork()` crashes, and C-compiler dependency requirements that break hermetic static binaries (`CGO_ENABLED=0`).
  - **Decision:**
    1. *Out-of-Process Sidecar First:* Adopt an isolated sidecar process architecture providing memory isolation, fault containment, and cross-platform zero-CGO static distribution.
    2. *Transport Tiers:*
       - **Tier 1:** Standard I/O with length-prefixed JSON-RPC 2.0 (LSP framing: `Content-Length: N\r\n\r\n{...}`). Universal, zero network ports, default.
       - **Tier 2:** Local IPC via Unix Domain Sockets (Linux/macOS) and Named Pipes (Windows: `\\.\pipe\...`) for high throughput (>80k req/s, sub-150µs latency).
       - **Tier 3:** gRPC / Protobuf over HTTP/2 for enterprise microservices and distributed sidecars.
    3. *Function Manifest:* Declared in `.gograft/bridge.yaml` with typed parameters, return schemas, error codes, timeouts, and idempotency flags.
    4. *Type Mapping:* String serialization for integers $> 2^{53}$ to prevent float64 truncation, Base64 for byte slices, and RFC 3339 for timestamps.
    5. *Error Handling:* Application domain errors map to `-32000`..`-32099` with structured payload `{kind, message, stack}`; host client wrappers catch RPC errors and re-raise native exceptions.
    6. *Resilience & Lifecycle:* Lazy process spawning / pre-warm, `hello` protocol handshake, `ping` health checks, exponential backoff crash recovery, and clean process tree termination.
    7. *Strangler Fallback:* Reversible kill-switch via `GOGRAFT_BRIDGE=off` or `GOGRAFT_UNIT_<id>=original` falling back to `_original_<name>` and tracking fallback counters for safe lift verification.

### [ADR-006: Security Engine Scope, Finding Model, and Staged Enforcement](docs/decisions/adr-006-security-engine-scope.md)
* **Status:** Resolved
* **Scope:** `internal/audit/`, `internal/gate/`, `internal/mcp/`, `cmd/gograft/audit.go`, `schemas/v2/` (Tasks S0–S9)
* **Summary:**
  - **Decision:** Single shared `internal/audit/` engine using `go/packages` and `go/analysis/checker`, consumed by gate check `security`, CLI `gograft audit` (`console`/`json`/`sarif`), and read-only MCP tool `audit_code`.
  - **Non-goals:** No zero-false-positive claims, no custom vuln DB (wrap `govulncheck`), no `--fix` or apply-fix MCP tool, heuristic prompt-injection lint is not a security boundary.
  - **Rollout:** Advisory in `v0.2.0` (`--security=enforce` opt-in), required in `v0.3.0` with an evidence-schema bump (aligned with ADR-008). Legacy secrets warn in `v0.2.0` (S8a) and add a best-effort redacted view in `v0.3.0` (S8b).

### [ADR-007: Canonical Owner Identity and Module Path Resolution](docs/decisions/adr-007-canonical-owner-identity.md)
* **Status:** Resolved
* **Scope:** Repository-wide, Task A1 (Finding F1)
* **Summary:**
  - **Context:** The repository was created and hosted under GitHub account `mohammedrefaat` (`github.com/mohammedrefaat/gograft`), while `go.mod`, package managers, documentation, and Cosign release signing configurations used `mohammedrefat` (single 'a'). This prevented `go install`, broke clone commands, and failed keyless Cosign signature verification against GitHub Actions OIDC workflow identities.
  - **Decision:**
    1. *Canonical Identity:* Establish `mohammedrefaat` as the canonical owner identity and module path (`github.com/mohammedrefaat/gograft`).
    2. *Module & Imports:* Update `go.mod` and rewrite all Go import paths across the codebase.
    3. *Cosign Workflow Identity:* Standardize `--certificate-identity-regexp` across all verification documentation and scripts to `^https://github\.com/mohammedrefaat/gograft/\.github/workflows/release\.yml@refs/tags/v.*$`.
    4. *Package Distributions:* Update `.goreleaser.yaml`, Homebrew tap, Scoop bucket, and npm package manifests.
    5. *Regression Test:* Enforce zero legacy occurrences via `cmd/gograft/owner_test.go`.

### [ADR-008: Gate Profile Alignment and Staged Security Rollout](docs/decisions/adr-008-gate-profile-staging.md)
* **Status:** Resolved
* **Scope:** `internal/gate/`, `internal/state/`, `internal/mcp/`, `schemas/v2/`, `docs/USER_GUIDE.md` (Task A6, Finding F7)
* **Summary:**
  - **Context:** `FullProfileChecks()` omitted `staticcheck` while `AllChecks()` included it, and evidence records lacked `profile_version` / `profile_checks` so `mark_verified` could not reject stale evidence.
  - **Decision (Option C — Staged Rollout):**
    1. *v1.1.0:* Add `staticcheck` to `FullProfileChecks()` and `internal/state/machine.go`; bump evidence schema to `schemas/v2/evidence.schema.json` (`schema_version: "v2"`, `profile_version: "1.1.0"`, `profile_checks`); enforce fail-closed rejection in `mark_verified` for stale evidence. Units already `Verified` under the older `full` definition must re-run `gate` before `promote`.
    2. *v1.2.0:* Run `security` in `gate` and scorecards as **advisory** (reported, non-blocking).
    3. *v1.3.0:* Promote `security` (and `security_parity` when cases exist) to **required** in `full` with a second evidence-schema bump.

### [ADR-009: Release Versioning Strategy (v1.x Series)](docs/decisions/adr-009-release-versioning-rebaseline.md)
* **Status:** Resolved
* **Scope:** Repository-wide release tags, packaging, docs, and `tools/genstatus`
* **Summary:**
  - **Context:** Go requires a `/v2` module path suffix for `v2+` tags, so `go install ...@latest` cannot resolve `v2+` tags on `github.com/mohammedrefaat/gograft`.
  - **Decision:** Keep the module path without `/v2` and use the `v1.x` product release series (`v1.1.0`, `v1.2.0`, `v1.3.0`), never reusing `v1.0.0`. Evidence `profile_version` (`"1.1.0"`) and `schemas/v2/` remain independently versioned.
