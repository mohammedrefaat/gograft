# Milestone Roadmap (v0.2.2 & Upcoming)

All core milestones (**M0–M7**), hot-path sidecars, and gate/security hardening features are included in **`v0.1.0`**, proven by automated test suites and verified.

---

## Shipped in `v0.1.0`

| Milestone / Track | Release | Proving CLI Command(s) | Proving Test File(s) | Scope & Deliverables | Exit Gate Status |
| :--- | :---: | :--- | :--- | :--- | :--- |
| **M0: Foundation** | `v0.1.0` | [`init`](../cmd/gograft/init.go), [`doctor`](../cmd/gograft/doctor.go), [`status`](../cmd/gograft/status.go), [`template`](../cmd/gograft/template.go) | [`cmd/gograft/cli_test.go`](../cmd/gograft/cli_test.go) | State machine (10 states), atomic I/O, file locks, fail-closed redactor, sandbox, CLI skeleton, ADR-001/002. | ✅ **Passed:** `gograft init` + `doctor` pass with clean validation. |
| **M1: Sandboxed Replay** | `v0.1.0` | [`record`](../cmd/gograft/record.go), [`replay`](../cmd/gograft/replay.go), [`diff`](../cmd/gograft/diff.go) | [`cmd/gograft/e2e_m1_test.go`](../cmd/gograft/e2e_m1_test.go) | Dual-run volatility detection, multi-mode comparator (exact, json, numeric, regex), concurrent replay engine. | ✅ **Passed:** 100% replay across 3 identical consecutive runs. |
| **M2: Front Door & Lift** | `v0.1.0` | [`verify`](../cmd/gograft/verify.go), [`approve`](../cmd/gograft/approve.go), [`promote`](../cmd/gograft/promote.go), [`cutover`](../cmd/gograft/cutover.go), [`lift`](../cmd/gograft/lift.go) | [`cmd/gograft/e2e_m2_test.go`](../cmd/gograft/e2e_m2_test.go), [`cmd/gograft/verify_approve_promote_test.go`](../cmd/gograft/verify_approve_promote_test.go) | Reverse proxy front door, emergency kill-switch (`KILL_SWITCH=1`), fallback monitoring, and `lift` command. | ✅ **Passed:** Full strangler lifecycle on demo CLI & HTTP applications. |
| **M3: Go Source Adapter** | `v0.1.0` | [`modernize`](../cmd/gograft/init.go), [`analyze`](../cmd/gograft/analyze.go) | [`cmd/gograft/modernize_test.go`](../cmd/gograft/modernize_test.go), [`cmd/gograft/dogfood_test.go`](../cmd/gograft/dogfood_test.go) | Go AST analyzer, type resolution, call graph dependency wave planner, `gograft modernize` workflow. | ✅ **Passed:** Real Go service ported with 0 mismatches. |
| **M4: Quality Gate & MCP** | `v0.1.0` | [`gate`](../cmd/gograft/gate.go), [`mcp`](../cmd/gograft/mcp.go) | [`cmd/gograft/m4_acceptance_test.go`](../cmd/gograft/m4_acceptance_test.go), [`cmd/gograft/mcp_test.go`](../cmd/gograft/mcp_test.go) | Multi-check toolchain quality gate runner (`AllChecks` / `FullProfileChecks`), scorecard engine, stdio MCP server (15 tools, see [STATUS.md](../STATUS.md)) with payload sanitization. | ✅ **Passed:** Autonomous AI agent ports a complete unit unaided. |
| **M5: Shadow & Capture** | `v0.1.0` | [`shadow`](../cmd/gograft/shadow.go) | [`cmd/gograft/m5_acceptance_test.go`](../cmd/gograft/m5_acceptance_test.go) | Real-time traffic shadowing, bounded pool with overflow counters, idempotent-only GET/HEAD default, capture ingestion. | ✅ **Passed:** Clean shadow log on live traffic + dogfood case study. |
| **M6: Python Adapter** | `v0.1.0` | [`init --source=python`](../cmd/gograft/init.go) | [`cmd/gograft/m6_acceptance_test.go`](../cmd/gograft/m6_acceptance_test.go) | Python source adapter (AST import analysis, pytest discovery, Subprocess, HTTP, C-Shared transports, foreign library wrappers). | ✅ **Passed:** Python CLI and FastAPI HTTP service ported + conformance suite pass. |
| **M7: TypeScript & Freeze** | `v0.1.0` | [`migrate`](../cmd/gograft/migrate.go), [`init --source=typescript`](../cmd/gograft/init.go) | [`cmd/gograft/m7_acceptance_test.go`](../cmd/gograft/m7_acceptance_test.go), [`cmd/gograft/migrate_test.go`](../cmd/gograft/migrate_test.go) | TypeScript/Node adapter (ESM/CommonJS, Jest/Vitest), `schemas/v1/` freeze, `gograft migrate`, `GOVERNANCE.md`. | ✅ **Passed:** Multi-unit open-source project fully lifted with zero fallback traffic. |
| **Hot-Path & JS** | `v0.1.0` | [`fuzz`](../cmd/gograft/fuzz.go), [`bench`](../cmd/gograft/bench.go), [`profile`](../cmd/gograft/profile.go), [`bridge`](../cmd/gograft/bridge.go), [`go`](../cmd/gograft/go.go), [`setup`](../cmd/gograft/setup.go) | [`cmd/gograft/go_test.go`](../cmd/gograft/go_test.go), [`cmd/gograft/companion_test.go`](../cmd/gograft/companion_test.go), [`cmd/gograft/setup_test.go`](../cmd/gograft/setup_test.go) | Stdio JSON-RPC sidecars (ADR-005), `fuzz`, `bench`, `profile`, `record --from-tests`/`--effects`, multi-tool `setup`, JS adapter, `schemas/v2/`. *(In `v0.2.2`, `origrunner` enables real dual-side `bench`, differential `fuzz` + redacted `--promote-findings`, and real Python/Node/Go `profile`; `gograft go` is reconnected to real `diff`, `fuzz`, `bench`, and `gate` [P1.7], while `EnableShadow` remains fail-closed — run `gograft shadow` separately.)* | ✅ **Passed:** 33/33 commands wired with E2E coverage + real-world Node/Python ports. |
| **Gate & Security Hardening** | `v0.1.0` | [`gate`](../cmd/gograft/gate.go), [`mcp`](../cmd/gograft/mcp.go) | [`cmd/gograft/owner_test.go`](../cmd/gograft/owner_test.go), [`cmd/gograft/mcp_test.go`](../cmd/gograft/mcp_test.go), [`cmd/gograft/stubs_guard_test.go`](../cmd/gograft/stubs_guard_test.go) | Canonical owner identity (ADR-007), code-derived docs (`tools/genstatus`), `staticcheck` in `full` gate + v2 evidence (ADR-008), expanded redactor, sandboxed sidecar builds, multi-language `inspect_unit`. | ✅ **Passed:** Full CI (`staticcheck`, `govulncheck`, `-race`, dogfood gate) & drift guards pass. |

---

## Current & Upcoming Releases

Planned security enhancements (tracked in [GOGRAFT_FIX_AND_SECURITY_PLAN.md](GOGRAFT_FIX_AND_SECURITY_PLAN.md)) and backend language adapters (built against the [`pkg/adapterkit`](../pkg/adapterkit/) contract and conformance suite):

- **`v0.1.0` & `v0.1.1` (Shipped — Initial Release, Hot-Path, Packaging & Security Hardening):** Full strangler workflow for **Go, Python, TypeScript, and JavaScript**, hot-path stdio sidecars, code-derived docs, canonical identity, expanded redactor (`redactor.Detect`), `staticcheck` in `full` gate with v2 evidence (now `profile_version: "1.2.0"` in `v0.2.2`, up from `"1.1.0"`), multi-language `inspect_unit`, sandboxed sidecar builds, verified cross-platform installers + npm package (`gograft@0.1.1`), self-contained Quickstart fixture, benchmark transparency, and CI supply-chain hardening.
- **`v0.2.0` / `v0.2.1` (Shipped — Security Advisory, Ruby Adapter & Docs Sync):**
  - *Security Engine:* Shared `internal/audit/` engine with type-checked `go/packages` driver (offline-by-default), first 8 Go security rules (`GA-SQLI`, `GA-CMDI`, `GA-WEAKRAND`, `GA-BODYLIMIT`, `GA-TLS`, `GA-SERVER`, `GA-SECRET`, `GA-WEAKHASH`), `security` gate check (advisory in `full`, opt-in `--security=enforce` / `--security=strict`), `gograft audit` CLI (`console`/`json`/`sarif`), read-only MCP `audit_code`, and legacy-tree secret warnings (`gograft audit secrets`).
  - *Ruby Backend Adapter (`adapters/source/ruby`):* Rails, Sinatra, Sidekiq, and Rack migration support, Bundler/`Gemfile` and `require_relative` wave analysis (space-separated and parenthesized calls), RSpec and Minitest discovery, and stdio JSON-RPC hot-path sidecar wrappers with Ruby-safe single-quoted escaping.
- **`v0.2.2` (Current — Verification Truth, Real Runners & Audit Fixes, ADR-010 / ADR-011):**
  - *Comparison, Evidence & Lifecycle Integrity (F1, F7, F8, F9, P1.6):* Case-shape default comparison (`http_contract` for HTTP; `stdout`, exact `stderr`, and `exit_code` for CLI), invariant that no `--mode` ignores CLI `exit_code` mismatch, `0/0` cases fail closed in `diff` and gate replay, `profile_version: "1.2.0"` required for **both** `replay` and `full` profiles (pre-`"1.2.0"` CLI units must re-run `gate`/`verify`), isolated-copy replay re-verification in `lift` (F8), clean-tree + real HEAD SHA enforcement via `gitutil` in `gate`/`verify` (F9), and `approve` evidence/commit enforcement (P1.6).
  - *Fail-Closed Redaction (F3):* Shared fail-closed redacting writer in `internal/redactor/` wired across `replay`, `verify`, `gate`, `fuzz`, `diff`, `bench`, `profile`, `report`, `SaveMismatchCase`, and `SaveScorecard`; `.gograft/reports/` gitignored by `gograft init`.
  - *Real Execution Runners (P1.1, P1.2, P1.3, P1.7, P1.8):* Typed `original` spec stored in `schemas/v2/units.schema.json` and executed sandboxed via `internal/origrunner/` (ADR-011); dual-side measured `bench` (or Go-only when unconfigured, no invented × 2.5); real differential `fuzz` with redacted real-original `--promote-findings`; real Python `cProfile`, Node `--cpu-prof`, and Go `pprof` profiling; `gograft go` / MCP `hotpath` reconnected to real `diff`, `fuzz`, `bench`, and `gate` (`EnableShadow` remains fail-closed, naming `gograft shadow`).
  - *P1.9 Critical Audit Fixes (`A-01`–`A-10`, [`docs/AUDIT_P1_9.md`](AUDIT_P1_9.md)):* Removed fabricated `companion.Report` metrics and fake `companion.Refresh` no-op; failed closed unconfigured Python/TS record & replay drivers; removed CLI sandbox `allowNet` bypass from `Input.Env`; closed redactor gaps (`Input.Files`, `ErrorMessage`, `Effects`, `[]byte`, `map[string]string`, `[]string`, single-line escaped PEM, bracketed log prefixes); wired MCP `shadow_status` to real mismatch logs.
- **`v0.3.0` (Planned — Security Parity Enforcement & Java / Kotlin JVM Adapter):**
  - *Security Parity:* Differential security parity (`security_parity` negative-case replay for authn/authz/validation/limits/method/traversal), `security` promoted to **required** in `full` with an evidence schema bump, redacted legacy tree view (`gograft view build`), heuristic `audit agent-config` lint, and release SBOM/`audit --deps`.
  - *Java & Kotlin (JVM) Backend Adapter (`adapters/source/jvm`):* Spring Boot, Quarkus, and Micronaut service analysis via Maven/Gradle dependency graphs, JUnit 5 `record --from-tests`, HTTP/gRPC strangler front-door routing, and stdio/IPC hot-path sidecars.
- **`v0.4.0` (Planned — PHP & C# / .NET Backend Adapters):**
  - *PHP Backend Adapter (`adapters/source/php`):* Laravel, Symfony, and legacy PHP monolith analysis via Composer dependency waves, PHPUnit `record --from-tests`, HTTP FPM/proxy shadowing, and CLI execution capture.
  - *C# / .NET Backend Adapter (`adapters/source/dotnet`):* ASP.NET Core, WCF, and worker service migration via `.csproj`/NuGet wave graphs, xUnit/NUnit `record --from-tests`, HTTP front-door cutover, and named-pipe/stdio sidecars.
- **`v0.5.0` (Planned — Rust & C / C++ Systems Adapters):**
  - *Rust Backend Adapter (`adapters/source/rust`):* Cargo workspace dependency waves, `cargo test` `record --from-tests`, Actix/Axum HTTP and CLI replay, and stdio/IPC sidecar interop.
  - *C / C++ Adapter (`adapters/source/cpp`):* CMake/Makefile unit discovery, GoogleTest/CTest `record --from-tests`, and stdio/C-ABI strangler bridges.
- **`v1.0.0` (Planned — General Availability & API Freeze):** Stable `pkg/adapterkit` and CLI contract freeze once core backend adapters and security parity gates are battle-tested in production.

### Language Adapter Roadmap Summary

| Release | Language(s) | Frameworks & Runtimes | Test Harness (`--from-tests`) | Primary Transports |
| :--- | :--- | :--- | :--- | :--- |
| **`v0.1.0`** *(Shipped)* | **Go, Python, TypeScript, JavaScript** | Go stdlib/HTTP, FastAPI/Flask, Express/Fastify, Node.js | `go test`, `pytest`, `jest` / `vitest` | Native Go, CLI, HTTP, Stdio JSON-RPC |
| **`v0.2.0`** *(Shipped)* | **Ruby** | Ruby on Rails, Sinatra, Rack, Sidekiq workers | `rspec`, `minitest` | CLI, HTTP, Stdio JSON-RPC |
| **`v0.3.0`** *(Planned)* | **Java, Kotlin (JVM)** | Spring Boot, Quarkus, Micronaut | `junit` (Maven / Gradle) | CLI, HTTP, gRPC / Stdio JSON-RPC |
| **`v0.4.0`** *(Planned)* | **PHP, C# / .NET** | Laravel, Symfony, ASP.NET Core, WCF | `phpunit`, `xunit` / `nunit` | CLI, HTTP, Named Pipe / Stdio JSON-RPC |
| **`v0.5.0`** *(Planned)* | **Rust, C / C++** | Axum, Actix, native services & libraries | `cargo test`, `gtest` / `ctest` | CLI, HTTP, C-ABI / Stdio JSON-RPC |

Want to request or contribute another backend runtime? Open a [Source Adapter Request](https://github.com/mohammedrefaat/gograft/issues/new?template=source_adapter_request.yml).

---

## Further Reading

- [STATUS.md](../STATUS.md) — Code-derived 33-command & 15-MCP-tool traceability matrix
- [CHANGELOG.md](../CHANGELOG.md) — Release history and upgrade notes
- [Task Plan (v3.1)](<gograft AI Agent Task Plan (v3.1).md>) — Detailed task backlog and dependencies
