<div align="center">

  <img src="https://raw.githubusercontent.com/mohammedrefaat/gograft/main/assets/gograft.svg" alt="gograft — AI-assisted, evidence-driven incremental migration to Go" width="380" />

  <h1>gograft</h1>
  <p><strong>An AI-assisted, evidence-driven framework for modernizing legacy applications to Go, safely and incrementally.</strong></p>
  <p><code>gograft</code> does not blindly translate your code. It orchestrates the migration process, captures existing behavior, verifies the Go implementation through behavioral replay and differential testing, and controls production cutovers. Engineers or AI agents implement the Go code; <code>gograft</code> makes the migration measurable and verifiable.</p>

  <p>
    <a href="https://github.com/mohammedrefaat/gograft/actions/workflows/ci.yml"><img src="https://github.com/mohammedrefaat/gograft/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://www.npmjs.com/package/gograft"><img src="https://img.shields.io/npm/v/gograft?logo=npm&color=CB3837" alt="npm version" /></a>
    <a href="https://www.npmjs.com/package/gograft"><img src="https://img.shields.io/npm/dm/gograft?logo=npm&color=34D399" alt="npm downloads" /></a>
    <a href="https://github.com/mohammedrefaat/gograft/stargazers"><img src="https://img.shields.io/github/stars/mohammedrefaat/gograft?style=flat&logo=github&color=F59E0B" alt="GitHub Stars" /></a>
    <a href="https://github.com/mohammedrefaat/gograft/blob/main/LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-6C7CFF.svg" alt="Apache 2.0" /></a>
  </p>

  <p>
    <a href="https://github.com/mohammedrefaat/gograft#quickstart">Quickstart</a> ·
    <a href="https://github.com/mohammedrefaat/gograft/blob/main/docs/features.md">Features</a> ·
    <a href="https://github.com/mohammedrefaat/gograft/blob/main/docs/install.md">Install &amp; Trust Model</a> ·
    <a href="https://github.com/mohammedrefaat/gograft/blob/main/docs/USER_GUIDE.md">User Guide</a> ·
    <a href="https://github.com/mohammedrefaat/gograft/blob/main/STATUS.md">CLI Matrix (33 Commands)</a> ·
    <a href="https://github.com/mohammedrefaat/gograft/blob/main/SECURITY.md">Security</a>
  </p>

</div>

---

## Why Incremental Migration?

| Risky Big-Bang Rewrite | Incremental Migration (`gograft`) |
| :--- | :--- |
| Replace the entire codebase at once | Migrate one dependency wave or hot function at a time |
| Discover regressions in production | Replay recorded fixtures & fuzz inputs before traffic moves |
| Progress trapped in chat sessions | Durable 10-state tracking in `.gograft/` JSON/JSONL |
| Blanket "tests passed" assumptions | Explicit parity tied to recorded vectors & commit SHAs |
| Unconstrained agent deployments | Human-only CLI controls (`approve`, `promote`, `lift`) |

> **Parity has limits.** Parity is claimed **only for recorded, observed, and fuzzed inputs**—never for unobserved execution paths.

---

## Installation

### Global CLI Install (Recommended for npm)

```bash
npm install -g gograft
gograft version && gograft doctor
```

### Run Without Installing Globally

```bash
npx gograft --help
```

### Supported Platforms

| OS | Architecture | Release Archive |
| :--- | :--- | :--- |
| **Linux** | `x64`, `arm64` | `gograft_<version>_Linux_*.tar.gz` |
| **macOS** | `x64` (Intel), `arm64` (Apple Silicon) | `gograft_<version>_macOS_*.tar.gz` |
| **Windows** | `x64` | `gograft_<version>_Windows_x86_64.zip` |

> For `win32/arm64` or Cosign-verified installation, see [docs/install.md](https://github.com/mohammedrefaat/gograft/blob/main/docs/install.md) or compile from source with `go install github.com/mohammedrefaat/gograft/cmd/gograft@latest`.

---

## Top Capabilities

1. **Dependency Wave Planning (`analyze`, `status`):** Analyzes Go, Python, TypeScript, JavaScript, and Ruby codebases into topological migration waves.
2. **Sandboxed Recording & Secret Redaction (`record`):** Captures real HTTP/CLI inputs, outputs, and side-effects with dual-run volatility detection and fail-closed in-memory secret substitution before anything touches disk.
3. **Deterministic Replay & Differential Testing (`replay`, `diff`, `fuzz`, `bench`, `profile`):** Concurrently replays cases sorted deterministically by `case_id`, with case-shape comparison defaults (CLI compares `stdout`, exact `stderr`, and `exit_code`; HTTP uses `http_contract`), differential fuzzing with redacted `--promote-findings`, dual-side measured benchmarks (or Go-only when unconfigured), and real `cProfile` / `--cpu-prof` / `pprof` profiling.
4. **Commit-Tied Quality Gates (`gate`):** Runs `build`, `format`, `vet`, `staticcheck`, `race`, `govulncheck`, `replay`, `error_paths`, and `api_compat`, emitting `schemas/v2/` evidence (`profile_version: "1.2.0"` required for both `replay` and `full` in `v0.2.2`) tied to the clean Git `HEAD` commit SHA.
5. **Strangler Front Door, Hot-Path Sidecars & MCP (`bridge`, `shadow`, `cutover`, `mcp`):** Incremental traffic routing with shadow mode and instant `KILL_SWITCH=1`, Go stdio JSON-RPC sidecars for Node.js/TypeScript/Python/Ruby hot paths, and a 15-tool `stdio` MCP server (`gograft setup` / `gograft mcp`) with strictly human-only cutover commands.

---

## Supported Languages & Runtimes

| Language / Runtime | Source Adapter | Test-Driven Recording (`--from-tests`) | Hot-Path Sidecar (`bridge`) | Notes |
| :--- | :--- | :--- | :--- | :--- |
| **TypeScript** | `adapters/source/typescript` | `jest` / `vitest` | Stdio JSON-RPC | ESM and CommonJS supported |
| **JavaScript / Node.js** | `adapters/source/javascript` | `jest` / `vitest` | Stdio JSON-RPC | Node.js services and CLI tools |
| **Python** | `adapters/source/python` | `pytest` | Stdio JSON-RPC (recommended) | C-Shared extension is experimental (GIL constraints) |
| **Ruby** | `adapters/source/ruby` | `rspec` / `minitest` | Stdio JSON-RPC | Rails, Sinatra, Rack, Sidekiq workers |
| **Go** | `adapters/source/golang` | `go test` | N/A (native Go) | `gograft modernize` creates `legacy/` + `modern/` |

---

## Quickstart Workflow

### 1. Initialize, Analyze, Record & Verify

```bash
# 1. Initialize workspace in a TypeScript/JavaScript/Python/Go project
gograft init --source=typescript --name=my-service .
gograft analyze --source=typescript --dir=.

# 2. Record baseline happy & error-path (trap) behavior
gograft record --unit=pricing --kind=happy --url=http://127.0.0.1:8081/health --dir=.
gograft record --unit=pricing --kind=trap --curl='curl -X POST http://127.0.0.1:8081/quote -H "Content-Type: application/json" -d "{\"sku\":\"WIDGET-1\",\"qty\":0}"' --dir=.

# 3. Implement Go port, then replay & diff against recorded vectors
gograft replay --unit=pricing --target=http://127.0.0.1:8082 --dir=.
gograft diff --unit=pricing --target=http://127.0.0.1:8082 --dir=.

# 4. Run commit-tied quality gate & human-only cutover
gograft gate --unit=pricing --profile=full --dir=.
gograft approve --unit=pricing --dir=.
gograft promote --unit=pricing --dir=.
```

### 2. AI-Assisted Workflow (MCP)

Register the 15-tool `stdio` MCP server (`gograft mcp`) with Claude Code, Cursor, Codex, Gemini, or OpenCode:

```bash
gograft setup
```

The agent receives sanitized unit metadata and diff mismatches, implements Go code within scope, and runs `verify_diff` / `run_gate`, while `approve`, `promote`, `lift`, `shadow`, and routing controls remain **strictly CLI-only**.

---

## Unit Lifecycle (10 States)

```text
Planned → Recorded → Ready → In Progress → Verified → Shadow → Approved → Cutover → Completed
                                  ↓
                               Blocked
```

All durable state, sanitized cases, and commit-tied evidence live locally under `.gograft/` (with ephemeral leases/locks in gitignored `.gograft/local/`). Zero telemetry is ever sent.

---

## Benchmarks

Historical local measurements from [`demo/real-world/`](https://github.com/mohammedrefaat/gograft/tree/main/demo/real-world) ([full case studies & methodology](https://github.com/mohammedrefaat/gograft/blob/main/docs/real-world.md)):

| Case Study | Workload | Replay Parity | p50 Latency (Baseline → Go) | Speedup / Throughput |
| :--- | :--- | :---: | :---: | :---: |
| **Node.js REST API** (`typicode/json-server`) | 5 mixed HTTP endpoints (`/health`, `/items`, `POST /items`, 404) | 100% (9/9) | `0.368 ms` → `0.266 ms` | **1.38x faster** (`+41.7%` req/s) |
| **Python Task Worker** | Process-level CLI tasks (`calc_stats`, `hash_payload`, `filter_records`) | 100% (8/8) | `84.159 ms` → `14.796 ms` | **5.69x faster** (`+472%` tasks/s) |

> **Methodology & Scope:** Recorded locally on Windows `x86_64` (Node.js `v26.12.1`, Python `3.15.2`, Go `go1.26+`; `go1.27.5+` required by `go.mod` to build `gograft`). The Node.js benchmark measures sequential local HTTP requests excluding startup overhead (`20` warm-up, `500` timed); the Python benchmark measures per-invocation `subprocess.run` including startup overhead (`5` warm-up, `200` timed). Hardware specs and variance were not recorded, and these local numbers are not universal performance guarantees.

---

## Security & Verification Model

1. **SHA-256 Verification in npm `postinstall`:** Downloads the matching prebuilt binary from [GitHub Releases](https://github.com/mohammedrefaat/gograft/releases) and verifies its **SHA-256** digest against `checksums.txt` (fail-closed on mismatch).
2. **Cosign Provenance Verification:** Unlike [`packaging/install.sh`](https://github.com/mohammedrefaat/gograft/blob/main/packaging/install.sh) and [`packaging/install.ps1`](https://github.com/mohammedrefaat/gograft/blob/main/packaging/install.ps1), npm `postinstall` does **not** invoke `cosign verify-blob` automatically. Verify `checksums.txt.sigstore.json` manually or use the official installer scripts when Cosign verification is required.
3. **No-Network Sandbox & Fail-Closed Redaction:** Sandboxed execution disables networking by default (`--allow-network` to opt in) and scrubs recognized secret formats in memory before writing to disk. See [SECURITY.md](https://github.com/mohammedrefaat/gograft/blob/main/SECURITY.md) for the full threat model and Tier 1 (Linux namespaces) vs Tier 2 (macOS/Windows best-effort) boundaries.

---

## Documentation

- [GitHub Repository](https://github.com/mohammedrefaat/gograft) · [Quickstart Guide](https://github.com/mohammedrefaat/gograft/blob/main/docs/quickstart.md) · [User Guide](https://github.com/mohammedrefaat/gograft/blob/main/docs/USER_GUIDE.md)
- [Features & Use Cases](https://github.com/mohammedrefaat/gograft/blob/main/docs/features.md) · [Hot-Path Sidecars](https://github.com/mohammedrefaat/gograft/blob/main/docs/hotpath.md) · [Whole-App Migrations](https://github.com/mohammedrefaat/gograft/blob/main/docs/whole-apps.md)
- [Architecture](https://github.com/mohammedrefaat/gograft/blob/main/docs/architecture.md) · [Semantic Pitfalls](https://github.com/mohammedrefaat/gograft/blob/main/docs/pitfalls.md) · [FAQ](https://github.com/mohammedrefaat/gograft/blob/main/docs/faq.md)
- [CHANGELOG](https://github.com/mohammedrefaat/gograft/blob/main/CHANGELOG.md) · [License (Apache-2.0)](https://github.com/mohammedrefaat/gograft/blob/main/LICENSE)
