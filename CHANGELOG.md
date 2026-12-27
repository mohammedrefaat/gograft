# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.2] - 2026-12-27

### Added
- **P1.1 — Original Unit Runner & Storage Contract (`internal/origrunner/`, `pkg/adapterkit/`, `schemas/v2/units.schema.json`, `internal/state/`, `internal/migrate/`, `cmd/gograft/record.go`, ADR-011)**:
  - Stores optional typed `original` (`*adapterkit.OriginalSpec`) on `.gograft/units/<id>.json` under `schemas/v2/units.schema.json` (`schemas/v1/` remains frozen).
  - Captures `original` explicitly during `gograft record` (`--cmd`, `--url`, `--curl`) without inferring commands or storing secrets.
  - Shared `internal/origrunner/` executes CLI originals exclusively through `internal/sandbox/` (no-network default, env allowlist, temp working copy, timeout/kill) and restricts HTTP originals to loopback unless `--allow-network` is explicitly set.
- **P1.2 — Dual-Side Comparative Benchmarking (`cmd/gograft/bench.go`, `internal/app/bench/`)**:
  - Benchmarks both original (`origrunner`, or `--original-cmd` / `--original-url` / `--original-cwd` / `--env-allow` / `--allow-network`) and Go targets across all recorded cases on the same transport, computing measured `original.mean_ns / go.mean_ns` speedup ratio.
  - Runs in measured Go-only mode when no original spec or override is configured (no invented `× 2.5` baseline timing). Propagates `SaveReport` errors and removes fallback defaults.
- **P1.3 — Real Differential Fuzzing & Redacted Promotion (`cmd/gograft/fuzz.go`, `internal/app/fuzz/`)**:
  - Sends each cloned mutated input to both original (`origrunner`) and target implementations; counts execution, timeout, and comparison errors on either side as failures and fails closed on `0/0` comparisons or missing original specs.
  - Re-enabled `--promote-findings` storing redacted **original** real output (not seed or target), buffering all lines before `MkdirAll`/append; added malformed-JSON string scrubbing (`MarshalRedactedReportJSON`) and report path traversal checks.
- **P1.8 — Real Execution Profiling (`cmd/gograft/profile.go`, `internal/app/profile/`)**:
  - Added real profiling runners for Python (`cProfile` + `pstats`), Node.js/TS/JS (`node --cpu-prof` V8 `.cpuprofile`), and Go (`go tool pprof -raw` via `go test`, `-cpuprofile`/`{cpuprofile}`, `GOGRAFT_CPUPROFILE`, or existing `--profile-file`).
  - Added `--cmd`, `--language`, `--cwd`, `--timeout`, and `--profile-file` flags; resolves commands via `origrunner.ResolveOriginalSpec` with workspace-contained `cwd`, deterministic sorting, and fail-closed errors when missing, HTTP, or unsupported.
- **P1.9 — "Plant a Fault" Security & Correctness Audit (`docs/AUDIT_P1_9.md`)**:
  - Documented 48 findings across redactor, sandbox, adapters, shadow/frontdoor, MCP, and companion packages (10 Critical, 14 High, 15 Medium, 9 Low); all 10 Critical findings (`A-01`–`A-10`) are fixed in this release.

### Security
- **F1 — Case-Shape Comparison Defaults, CLI Exit-Code Enforcement & Evidence Invalidation (`internal/replay/`, `internal/comparator/`, `internal/state/`, `internal/lift/`, `pkg/adapterkit/`, `schemas/v2/evidence.schema.json`)**:
  - Default comparison mode is now selected from case shape instead of hardcoded to `http_contract`: HTTP cases (non-empty `Input.Method` or non-zero `ExpectedOutput.StatusCode`) keep `http_contract`, while CLI/subprocess cases compare `stdout`, exact `stderr` (`expected.Stderr == actual.Stderr`; declare volatile `stderr` normalizers explicitly in `.gograft/rules.json`), and `exit_code`.
  - Hard invariant: no `--mode` override may ignore a mismatched or unexpected non-zero `exit_code` on a CLI case.
  - Bumped evidence `profile_version` from `"1.1.0"` to `"1.2.0"` (decoupled from product tag `v0.2.2` per amended ADR-009; `schemas/v1/` remains frozen). Both `replay` and `full` profiles now require `schema_version: "v2"`, `profile_version: "1.2.0"`, and non-empty `profile_checks` in `ValidateEvidenceForUnit` and `isEvidenceValidForProfile`.
  - **Re-verification required:** All CLI units already at `Verified`, `Shadow`, `Approved`, or `Cutover` under pre-`"1.2.0"` evidence MUST re-run `gograft gate` (or `gograft verify`) before `promote` or `lift`. Any pre-fix unit with `metadata.kind = "hotpath"` produced by `gograft go` must be treated as unverified, reset, and re-verified.
- **F3 — Fail-Closed Report & Terminal Output Redaction (`internal/redactor/writer.go`, `cmd/gograft/`)**:
  - Added a shared fail-closed redacting writer in `internal/redactor/` (atomic temp → `fsync` → rename; aborts without writing on redaction error) while keeping comparisons on raw unredacted values in memory.
  - Wired fail-closed redaction across `replay`, `verify`, `gate`, `fuzz`, `diff`, `bench`, `profile`, `report`, `comparator.SaveMismatchCase`, and `scorecard.SaveScorecard`, plus mismatch-path sibling redaction so secrets emitted by failing targets do not leak to `.gograft/reports/` or terminal/CI output.
  - `gograft init` now adds `.gograft/reports/` to `.gitignore` alongside `.gograft/local/`.
- **Critical Audit Fixes `A-06`–`A-09` (`adapters/application/cli/`, `internal/redactor/`)**:
  - **`A-06`:** Removed silent CLI sandbox `allowNet = true` bypass triggered by `HTTP_PROXY`, `SMTP_PORT`, or `SMTP_SERVER` in case `Input.Env`.
  - **`A-07`:** `RedactCase` now redacts `Input.Files`, `ExpectedOutput.ErrorMessage`, `Effects`, and `ExpectedOutput.Effects`.
  - **`A-08`:** `RedactValue` / payload redaction now handles `map[string]string`, `[]string`, and `[]byte` (no silent pass-through).
  - **`A-09`:** `SubstitutePEM` now handles single-line JSON-escaped PEM keys (`\\n` / `\\r\\n`) and fails closed when fewer than 2 lines remain (plus bracketed log prefix redaction fix).

### Fixed
- **F2 & P1.7 — Reconnected Fail-Closed `gograft go` & MCP `hotpath` (`internal/app/hotpath/`, `cmd/gograft/go.go`, `internal/mcp/tools.go`)**: Require an existing unit and non-empty recorded cases (no invented cases), reconnect `ReplayAndDiff`, `FuzzAndBench`, and `RunGate` to the real `diff`, `fuzz` (via `origrunner`), `bench`, and `gate` (`profile_version: "1.2.0"`, clean-tree/HEAD SHA via `gitutil`) use cases, keep `EnableShadow` fail-closed (`ErrNotSupported`, stops before shadow activation; run `gograft shadow` separately), redact summaries/errors via `internal/redactor`, and persist unit lifecycle state changes exclusively via `store.Transition` (no direct `SaveUnit` bypasses).
- **F4–F6 (Phase 0 Baseline, Superseded for Real Runners by P1.2/P1.3/P1.8)**: Required `--target` in `fuzz` and `bench`, counted target errors as failures, failed closed on `0/0` comparisons, removed invented `Go latency × 2.5` baseline timing and hardcoded profiling candidates, and added real execution runners in P1.2 (`bench`), P1.3 (`fuzz` + redacted `--promote-findings`), and P1.8 (`profile`).
- **F7 — `diff` & Gate Replay Port Fail Closed on Zero Cases (`cmd/gograft/diff.go`, `internal/app/diff/`, `internal/app/gate/port.go`)**: Both `gograft diff` and the gate replay check (`DefaultGatePort`) now fail closed on `0/0` cases instead of returning pass.
- **F8 — `lift` Isolated-Copy Replay Re-Verification (`internal/lift/`, `cmd/gograft/lift.go`)**: `gograft lift` requires a replay runner (`--target`) and re-verifies cases inside an isolated copy before retiring legacy bridges; fails closed on stale `profile_version` or mismatches.
- **F9 — Clean-Tree & Real HEAD SHA Enforcement (`internal/gitutil/`, `cmd/gograft/gate.go`, `cmd/gograft/verify.go`)**: Enforces clean working tree and binds evidence to the real Git `HEAD` commit SHA via `internal/gitutil`.
- **P1.6 — `approve` Evidence & Commit Enforcement (`cmd/gograft/approve.go`)**: Enforces valid `profile_version: "1.2.0"` evidence and exact commit SHA match via `gitutil` before advancing to `Approved`.
- **Critical Audit Fixes `A-01`–`A-05`, `A-10` (`internal/app/companion/`, `adapters/source/python/`, `adapters/source/typescript/`, `internal/mcp/`)**:
  - **`A-01`:** `companion.Report` loads real evidence/reports (reports `"not run"` / `nil` when missing; removed fabricated `3.4`, `4.2`, `1.2`, `100.0`, `"clean"`, `"passed"`).
  - **`A-02`:** `companion.Refresh` fails closed with `"not supported"` naming `gograft record`/`replay`/`diff`/`gate` (no fake `"clean"` no-op).
  - **`A-03`:** `python.Adapter.RecordCases` fails closed when unconfigured (no synthetic `{"status": "ok"}` cases).
  - **`A-04`:** Python replay drivers fail closed when unconfigured; deleted `normalizeReplayOutput` echo.
  - **`A-05`:** TypeScript replay drivers fail closed when unconfigured; removed inline `node -e` / in-memory `{"status": "ok"}` fallbacks.
  - **`A-10`:** MCP `shadow_status` reads real `.gograft/reports/shadow_mismatches.jsonl` counts (removed hardcoded zeros) and propagates parse/store errors.
- **Evidence Profile Version Wiring (`internal/app/gate/usecase.go`, `internal/mcp/tools.go`)**: Updated gate use case and MCP `run_gate` to emit `adapterkit.CurrentProfileVersion` (`"1.2.0"`).

## [0.2.1] - 2026-12-21

### Changed
- **Documentation & npm Packaging Sync**: Updated `README.md`, `README.ar.md`, `packaging/npm/README.md`, `packaging/npm/package.json` (`0.2.1`, added `ruby` keyword), `AGENTS.md` (added Rule 11 requiring docs updates for any new language or feature), `CLAUDE.md`, `ADOPTION_PLAYBOOK.md`, `docs/roadmap.md`, `docs/features.md`, `docs/faq.md`, `docs/index.html`, `docs/USER_GUIDE.md`, `docs/whole-apps.md`, `docs/pitfalls.md`, `docs/GOGRAFT_FIX_AND_SECURITY_PLAN.md`, and `.github/ISSUE_TEMPLATE/bug_report.yml` to reflect Ruby support, 33 CLI commands, 15 MCP tools, `adapters/source/golang`, and `v0.2.0`/`v0.2.1`.

## [0.2.0] - 2026-12-21

### Added
- **Security Audit Engine (`internal/audit/`)**: Replaced the hand-rolled analyzer driver with `golang.org/x/tools/go/packages` and `go/analysis/checker` (real `TypesInfo`, `Pkg`, `Requires`/`ResultOf`, offline-by-default loading with `GOPROXY=off`, `GOSUMDB=off`, `GOTOOLCHAIN=local`), deterministic sorting, `//ga:ignore <RULE-ID> <reason>` suppression requiring a non-empty reason, `schemas/v2/audit.report.schema.json`, and `console`/`json`/`sarif` (SARIF 2.1.0) reporters (ADR-006).
- **8 Built-In Go Security Rules (`internal/audit/rules/`)**: `GA-SQLI`, `GA-CMDI` (including options before `-c`), `GA-WEAKRAND` (`ast.ValueSpec` and `ast.AssignStmt`), `GA-BODYLIMIT`, `GA-TLS`, `GA-SERVER` (including `ReadHeaderTimeout: 0`, without flagging `(*http.Server).ListenAndServe` method calls), `GA-SECRET` (reusing `internal/redactor.Detect`, camelCase & snake_case, full literal scan, complete placeholder matching), and `GA-WEAKHASH`.
- **Advisory Security Gate (`internal/gate/security.go`)**: Added `CheckSecurity` (`advisory` in `full` by default per ADR-008, opt-in `--security=enforce` / `--security=strict`), optional `gosec` executor under `AllowMissingTools`, `StatusAdvisory` in `schemas/v2/gate.output.schema.json`, and `Config.Env` forwarding.
- **CLI `gograft audit` & Legacy Secrets Warnings (`cmd/gograft/audit.go`)**: Added `gograft audit` (`--format console|json|sarif`, `--out`, `--min-severity`, `--strict`, consistent exit threshold via `HasBlockingFindings`) and `gograft audit secrets` (`--json`, `--fail-on-secrets`, multiline PEM scanning, regular-file guard, never prints secret values). Added non-blocking secret warnings in `doctor`, `init`, and `record`.
- **Read-Only MCP Tool `audit_code`**: Added `audit_code` (15 total MCP tools, 33 total CLI commands) with `EvalSymlinks` workspace-root containment (including `unit_id` traversal protection) and `sanitize.WrapUntrusted` output framing. Regenerated `STATUS.md`, `AGENTS.md`, `CLAUDE.md`, `SECURITY.md`, and `templates/`.
- **Ruby Source Adapter (`adapters/source/ruby/`)**: Added Ruby backend adapter with Bundler/`Gemfile` and framework detection (`rails`, `sinatra`, `sidekiq`, `rack`), `require_relative` wave analysis (space-separated and parenthesized calls, cycle handling), RSpec/Minitest test discovery, and stdio JSON-RPC 2.0 sidecar bridge wrapper with Ruby single-quoted string escaping.
- **Cross-OS Live Release & npm Smoke Verification (`release.yml`)**: Added `verify-live-release` (running real `cosign` verification via `install.sh` / `install.ps1` across `ubuntu-latest`, `macos-latest`, and `windows-latest`) and `verify-live-npm` jobs to `.github/workflows/release.yml`, with `workflow_dispatch` `verify_tag` support.
- **README npm Downloads Badge**: Added automatic Shields.io monthly npm downloads badge to `README.md` and `README.ar.md`.

### Changed
- **Roadmap & Audit Sync**: Re-aligned `docs/GOGRAFT_FIX_AND_SECURITY_PLAN.md` (marking Part A shipped in `v0.1.0` and aligning Part B with `v0.2.0`/`v0.3.0`) and updated `LAUNCH_READINESS_AUDIT.md` and `docs/roadmap.md` to reflect `v0.1.1` npm publication and GitHub repository homepage configuration.

### Security
- **Go Toolchain Upgrade (`1.27.5`)**: Bumped `go.mod` and docs minimum Go toolchain from `1.27.4` to `1.27.5` to remediate stdlib vulnerabilities `GO-2026-7052` (`net/http/internal/http2`) and `GO-2026-7038` (`encoding/json`) reported by `govulncheck`.

### Fixed
- **Frontdoor Fallback Lock Timeout (`internal/frontdoor/fallback.go`)**: Raised write-lock acquisition timeout from `10s` to `30s` to prevent `context deadline exceeded` under heavy Windows CI concurrency.
- **Unix Installer Checksum Matching (`packaging/install.sh`)**: Switched `checksums.txt` lookup from substring `grep -F` to exact filename matching (`awk '$2 == file'`) so `.sbom.json` lines in GoReleaser `checksums.txt` no longer fail `sha256sum -c` / `shasum -c`.
- **Live npm Smoke Verification (`release.yml`)**: Extended `verify-live-npm` retry window (12 × 15s with `--prefer-online`) to tolerate npm registry CDN propagation lag immediately after `publish-npm`.

## [0.1.1] - 2026-12-10

### Added
- **Automated npm Publishing (`release.yml`)**: Added `publish-npm` job to sync `packaging/npm/package.json` with `v*` release tags, verify `packaging/npm` tests/tarball, and publish to npm with `--provenance` (via Trusted Publishing OIDC or `NPM_TOKEN`).
- **README & Installation Docs**: Added GitHub Stars and npm badges to `README.md` / `README.ar.md`, and documented `npm install -g gograft` / `npx gograft` in README and `docs/install.md` / `docs/packaging.md`.

### Fixed
- **npm Packaging Hygiene**: Normalized `repository.url`, enforced `LF` line endings on `packaging/npm/bin/cli.js` via `.gitattributes`, excluded local binaries in `package.json`, added `keywords` and `engines.node >= 18`, and updated `packaging/npm/test/install.test.js` to validate SemVer across releases.

## [0.1.0] - 2026-12-07

Initial release of `gograft`.

### Added
- **Incremental Strangler Migration Orchestrator**: 10-state unit lifecycle engine (`Planned` → `Recorded` → `Ready` → `In Progress` → `Verified` → `Shadow` → `Approved` → `Cutover` → `Completed`, plus `Blocked`) with atomic writes and OS file locks under `.gograft/`.
- **Source & Application Adapters**: Go (including `gograft modernize` three-tier layout), Python, TypeScript, and JavaScript source adapters, plus CLI, HTTP, Library, and Worker application adapters conforming to `pkg/adapterkit`.
- **Sandboxed Recording, Replay & Differential Testing**: Dual-run volatility detection, test-driven recording (`record --from-tests`), outbound side-effect capture (`record --effects`), multi-mode comparator, concurrent deterministic replay (`replay`, `diff`), differential fuzzing (`fuzz`), latency/allocation benchmarks (`bench`), and execution profiling (`profile`).
- **Hot-Path Strangler Sidecars**: Out-of-process stdio JSON-RPC 2.0 bridge scaffolding (`bridge`, `go`, `enable`, `disable`, `refresh`, `clean`, `report`, `map`) with automatic crash recovery and kill-switch fallback (`GOGRAFT_BRIDGE=off`, `GOGRAFT_UNIT_<id>=original`).
- **Commit-Tied Quality Gates & Evidence**: Full quality gate pipeline (`build`, `format`, `vet`, `staticcheck`, `race`, `govulncheck`, `replay`, `error_paths`, `api_compat`) writing `schemas/v2/` evidence tied to the HEAD commit SHA, plus `schemas/v1/` frozen workspace schemas and `gograft migrate`.
- **AI Agent Integration & Human-Only Controls**: `gograft mcp` (`stdio` server exposing 14 sanitized agent tools), `gograft setup` / `gograft template` for Claude Code, Codex, Cursor, Gemini, and OpenCode, and strict CLI-only human boundaries for `approve`, `promote`, `lift`, `shadow`, and `cutover` (Rule R-1).
- **Verified Distribution & Quickstart**: Cross-platform release builds via GoReleaser with SHA-256 checksums, Syft SBOMs, keyless Sigstore Cosign signatures, SLSA provenance attestations, verified installer scripts (`packaging/install.sh`, `packaging/install.ps1`), npm wrapper (`packaging/npm`), composite GitHub Action (`action.yml`), and self-contained Quickstart fixture (`demo/quickstart/`).

### Security
- **Fail-Closed Redaction**: Core-owned in-memory secret detection and format-preserving substitution (`redactor.Detect`) before any disk write.
- **No-Network Sandbox by Default**: Linux kernel namespaces (`unshare`/cgroups) and best-effort macOS/Windows process isolation with env allowlisting and offline sidecar builds.
- **Supply-Chain Hardening**: SHA-pinned GitHub Actions workflows, `staticcheck` + `govulncheck` CI enforcement, and `TestCanonicalOwnerIdentity` / `TestMCPDoesNotExposeHumanOnlyTools` guards.
