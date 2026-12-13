# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added
- **Cross-OS Live Release & npm Smoke Verification (`release.yml`)**: Added `verify-live-release` (running real `cosign` verification via `install.sh` / `install.ps1` across `ubuntu-latest`, `macos-latest`, and `windows-latest`) and `verify-live-npm` jobs to `.github/workflows/release.yml`, with `workflow_dispatch` `verify_tag` support.
- **README npm Downloads Badge**: Added automatic Shields.io monthly npm downloads badge to `README.md` and `README.ar.md`.

### Changed
- **Roadmap & Audit Sync**: Re-aligned `docs/GOGRAFT_FIX_AND_SECURITY_PLAN.md` (marking Part A shipped in `v0.1.0` and aligning Part B with `v0.2.0`/`v0.3.0`) and updated `LAUNCH_READINESS_AUDIT.md` and `docs/roadmap.md` to reflect `v0.1.1` npm publication and GitHub repository homepage configuration.

### Security
- **Go Toolchain Upgrade (`1.27.5`)**: Bumped `go.mod` and docs minimum Go toolchain from `1.27.4` to `1.27.5` to remediate stdlib vulnerabilities `GO-2026-7052` (`net/http/internal/http2`) and `GO-2026-7038` (`encoding/json`) reported by `govulncheck`.

### Fixed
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
