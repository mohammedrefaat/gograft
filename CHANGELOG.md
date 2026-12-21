# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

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
