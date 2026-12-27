<div align="center">

  <img src="assets/gograft.svg" alt="A Gopher transforms multi-language code into clean, modular Go blocks" width="440" />

  <h1>gograft</h1>
  <p><strong>An AI-assisted, evidence-driven framework for modernizing legacy applications to Go, safely and incrementally.</strong></p>
  <p>gograft does not blindly translate your code. It orchestrates the migration process, captures existing behavior, verifies the Go implementation through behavioral replay and differential testing, and controls production cutovers. Engineers or AI agents implement the Go code; gograft makes the migration measurable and verifiable.</p>

  <p>
    <a href="https://github.com/mohammedrefaat/gograft/actions/workflows/ci.yml"><img src="https://github.com/mohammedrefaat/gograft/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <a href="https://go.dev/"><img src="https://img.shields.io/badge/Go-1.27.5%2B-00ADD8?logo=go" alt="Go 1.27.5+" /></a>
    <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-6C7CFF.svg" alt="Apache 2.0" /></a>
    <a href="https://github.com/mohammedrefaat/gograft/releases"><img src="https://img.shields.io/github/v/release/mohammedrefaat/gograft?color=34D399" alt="Release" /></a>
    <a href="https://github.com/mohammedrefaat/gograft/stargazers"><img src="https://img.shields.io/github/stars/mohammedrefaat/gograft?style=flat&logo=github&color=F59E0B" alt="GitHub Stars" /></a>
    <a href="https://www.npmjs.com/package/gograft"><img src="https://img.shields.io/npm/v/gograft?logo=npm&color=CB3837" alt="npm" /></a>
    <a href="https://www.npmjs.com/package/gograft"><img src="https://img.shields.io/npm/dm/gograft?logo=npm&color=34D399" alt="npm downloads" /></a>
  </p>

  <p>
    <a href="#quickstart">Quickstart</a> ·
    <a href="docs/features.md">Features &amp; Use Cases</a> ·
    <a href="docs/install.md">Install</a> ·
    <a href="docs/roadmap.md">Roadmap</a> ·
    <a href="docs/USER_GUIDE.md">User Guide</a> ·
    <a href="STATUS.md">Status (33/33)</a> ·
    <a href="SECURITY.md">Security</a>
  </p>

  <p>
    <strong>Languages:</strong>
    <a href="README.md">English</a> ·
    <a href="README.ar.md">العربية</a>
  </p>

  <br />
  <img src="assets/demo-workflow.svg" alt="gograft record, replay, and verify terminal workflow demo" width="760" />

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

> [!IMPORTANT]
> **Parity has limits.** Parity is claimed **only for recorded, observed, and fuzzed inputs**—never for unobserved execution paths.

---

## Top 5 Features

1. **Dependency Wave Planning:** Analyzes Go, Python, TypeScript, JavaScript, and Ruby codebases into topological migration waves (`analyze`, `status`).
2. **Sandboxed Recording & Redaction:** Captures real inputs, outputs, and side-effects with dual-run volatility detection and in-memory secret redaction (`record`).
3. **Deterministic Replay & Verification:** Concurrently replays cases sorted by `case_id` (`replay`, `diff` — CLI defaults compare `stdout`, exact `stderr`, and `exit_code`; HTTP keeps `http_contract`), differential fuzzing against both original & target (`fuzz --target`, with redacted `--promote-findings`), dual-side measured benchmarks (`bench --target`), and real profiling (`profile` via Python `cProfile`, Node `--cpu-prof`, Go `pprof`).
4. **Commit-Tied Quality Gates:** Runs `build`, `format`, `vet`, `staticcheck`, `race`, `govulncheck`, `replay`, `error_paths`, and `api_compat` (`gate`), writing v2 evidence tied to a commit SHA.
5. **Strangler Front Door, Hot-Path Sidecars & MCP:** Incremental traffic routing with shadow mode and `KILL_SWITCH=1`, Go stdio JSON-RPC sidecars for Python/Node/Ruby, and 15 scoped MCP tools (`mcp`, including read-only `audit_code`) with human-only cutover controls.

See [docs/features.md](docs/features.md) for detailed capabilities and use cases.

---

## Quickstart

### 1. Install

**Option A — Verified Installer Scripts ([GitHub Releases](https://github.com/mohammedrefaat/gograft/releases)):**
```bash
# Linux / macOS (verifies Cosign signature + SHA-256 checksum)
curl -fsSL https://raw.githubusercontent.com/mohammedrefaat/gograft/main/packaging/install.sh | bash
```
```powershell
# Windows PowerShell (verifies Cosign signature + SHA-256 checksum)
irm https://raw.githubusercontent.com/mohammedrefaat/gograft/main/packaging/install.ps1 | iex
```
See [docs/install.md](docs/install.md) for manual verification steps and the release trust model.

**Option B — Go Toolchain (`Go 1.27.5+`):**
```bash
go install github.com/mohammedrefaat/gograft/cmd/gograft@latest
```

**Option C — npm (`Node.js 18+`, verifies SHA-256):**
```bash
npm install -g gograft
# or run without global install:
npx gograft version
```

Verify installation:
```bash
gograft version && gograft doctor
```

### 2. Run the 5-Minute Self-Contained Demo

Try the included Python pricing service in [`demo/quickstart/`](demo/quickstart/)—no external dependencies required:

```bash
# Automated end-to-end run (initializes, records 5 cases, builds Go port, replays & diffs)
bash demo/quickstart/run_quickstart.sh
```

Or step through it manually (full guide in [docs/quickstart.md](docs/quickstart.md)):

```bash
WORK_DIR=$(mktemp -d) && cp -r demo/quickstart/. "$WORK_DIR/" && cd "$WORK_DIR"
gograft init --source=python --name=pricing-service .
gograft analyze --source=python --dir=.

# Terminal 1: start Python baseline
PORT=8081 python3 python/app.py

# Terminal 2: record happy & error-path (trap) cases
gograft record --unit=pricing --kind=happy --url=http://127.0.0.1:8081/health --dir=.
gograft record --unit=pricing --kind=happy --curl='curl -X POST http://127.0.0.1:8081/quote -H "Content-Type: application/json" -d "{\"sku\":\"WIDGET-1\",\"qty\":3}"' --dir=.
gograft record --unit=pricing --kind=trap --curl='curl -X POST http://127.0.0.1:8081/quote -H "Content-Type: application/json" -d "{\"sku\":\"WIDGET-1\",\"qty\":0}"' --dir=.

# Terminal 3: start Go port
PORT=8082 go run ./go

# Terminal 2: replay & verify parity
gograft replay --unit=pricing --target=http://127.0.0.1:8082 --dir=.
gograft diff --unit=pricing --target=http://127.0.0.1:8082 --dir=.
```

### 3. Manual vs. AI-Assisted Workflows

- **Manual Workflow:** Engineers write the Go implementation directly, run `replay` / `diff` / `gate`, and control `approve`, `promote`, and `lift`.
- **AI-Assisted Workflow (MCP):** Run `gograft setup` to register the 15-tool `stdio` MCP server (`gograft mcp`) with Claude Code, Cursor, Codex, Gemini, or OpenCode. The agent receives sanitized unit metadata and diff mismatches, writes Go code in scope, and runs `verify_diff` / `run_gate`—while `approve`, `promote`, `lift`, and routing remain **human-only CLI commands**. See [docs/quickstart.md](docs/quickstart.md).

---

## Supported Languages

| Language / Runtime | Source Adapter | Test-Driven Recording (`--from-tests`) | Hot-Path Sidecar (`bridge`) | Notes |
| :--- | :--- | :--- | :--- | :--- |
| **Go** | `adapters/source/golang` | `go test` | N/A (native Go) | `gograft modernize` creates `legacy/` + `modern/` |
| **Python** | `adapters/source/python` | `pytest` | Stdio JSON-RPC (recommended) | C-Shared extension is experimental (GIL constraints) |
| **TypeScript** | `adapters/source/typescript` | `jest` / `vitest` | Stdio JSON-RPC | ESM and CommonJS supported |
| **JavaScript** | `adapters/source/javascript` | `jest` / `vitest` | Stdio JSON-RPC | Node.js services and CLI tools |
| **Ruby** | `adapters/source/ruby` | `rspec` / `minitest` | Stdio JSON-RPC | Rails, Sinatra, Rack, Sidekiq workers |

---

## Architecture

```mermaid
flowchart LR
    A["1. Analyze & Plan<br/>(Dependency Waves)"] --> B["2. Sandboxed Record<br/>& Redaction"]
    B --> C["3. Port Unit /<br/>Hot-Path to Go"]
    C --> D["4. Replay, Fuzz &<br/>Quality Gate"]
    D -->|Mismatch| C
    D -->|Verified Evidence| E["5. Shadow Mode<br/>(Live Traffic)"]
    E --> F["6. Human CLI<br/>Approve & Promote"]
    F --> G["7. Strangler Lift"]
```

- **Local-First & Zero Telemetry:** All state, cases, and evidence live in `.gograft/` (leases/locks in gitignored `.gograft/local/`).
- **MCP Guardrails:** `gograft mcp` exposes 15 agent tools over `stdio`; `approve`, `promote`, `lift`, `shadow`, and routing controls are strictly CLI-only.
- See [docs/architecture.md](docs/architecture.md) and [STATUS.md](STATUS.md) for the full design and 33-command matrix.

---

## Benchmarks

Reproducible local benchmarks from `demo/real-world/` ([full case studies](docs/real-world.md)):

| Case Study | Workload | Replay Parity | p50 Latency (Baseline → Go) | Speedup / Throughput |
| :--- | :--- | :---: | :---: | :---: |
| **Node.js REST API** (`typicode/json-server`) | 5 mixed HTTP endpoints (`/health`, `/items`, `POST /items`, 404) | 100% (9/9) | `0.368 ms` → `0.266 ms` | **1.38x faster** (`+41.7%` req/s) |
| **Python Task Worker** | Process-level CLI tasks (`calc_stats`, `hash_payload`, `filter_records`) | 100% (8/8) | `84.159 ms` → `14.796 ms` | **5.69x faster** (`+472%` tasks/s) |

**Methodology, Transparency & Reproducibility:**
- **Recorded Environment:** Windows (`x86_64`/`amd64`), Node.js `v26.12.1`, Python `3.15.2`, Go `go1.26+` at capture time (`go1.27.5+` required by `go.mod` to build `gograft`). Hardware specs (CPU/RAM) and variance/standard deviation were not recorded in the historical `raw_bench_*.json` runs.
- **Comparison Scope & Overhead:**
  - Node.js ([`bench.js`](demo/real-world/node-rest-api/bench.js)): End-to-end sequential HTTP requests against a long-running local server (excludes process startup overhead); `20` warm-up requests, `500` timed requests. Reproduce: `make demo-node`.
  - Python ([`bench.py`](demo/real-world/python-worker/bench.py)): Per-invocation subprocess execution (`subprocess.run`) including **process startup overhead** on every iteration; `5` warm-up runs, `200` Python and `200` Go timed runs in the recorded JSONs (`bench.py` defaults Go to `1,000` on re-runs). Reproduce: `make demo-python`.
- **Raw Data & Scripts:** [`node-rest-api/RESULTS.md`](demo/real-world/node-rest-api/RESULTS.md) ([`raw_bench_node.json`](demo/real-world/node-rest-api/raw_bench_node.json), [`raw_bench_go.json`](demo/real-world/node-rest-api/raw_bench_go.json)) · [`python-worker/RESULTS.md`](demo/real-world/python-worker/RESULTS.md) ([`raw_bench_python.json`](demo/real-world/python-worker/raw_bench_python.json), [`raw_bench_go.json`](demo/real-world/python-worker/raw_bench_go.json)).
- **Scope Caveat:** These are historical local measurements for these specific workloads and environments—they are **not** independently reproducible performance guarantees across arbitrary applications. See [docs/real-world.md](docs/real-world.md) for the reproducible benchmark procedure.

---

## Comparison with Similar Tools

`gograft` solves a different problem from AST transformation tools: it orchestrates the **migration workflow and behavioral parity verification**, while you or an AI agent write the Go code.

| Tool | Primary Focus | Cross-Language | Behavioral Parity & Replay | Strangler Cutover & Gates |
| :--- | :--- | :---: | :---: | :---: |
| **gograft** | **Migration workflow orchestration & parity verification** | ✅ (Go, Python, TS, JS, Ruby → Go) | ✅ Sandboxed record, replay, target fuzz, shadow | ✅ 10-state lifecycle, quality gates, human cutover |
| **OpenRewrite** | Automated AST/recipe refactoring (Java, etc.) | ❌ (same-ecosystem recipes) | ❌ Relies on existing test suite | ❌ |
| **Grit (GritQL)** | Declarative structural code search & rewrite | ⚠️ Per-language patterns | ❌ | ❌ |
| **ast-grep** | Fast AST-based code search & rewrite | ⚠️ Per-language rules | ❌ | ❌ |
| **Sourcery** | Automated Python/JS refactoring & code review | ❌ | ❌ | ❌ |

---

## Security Boundaries

- **Linux Namespaces (Tier 1 — Strongest):** On Linux, `internal/sandbox` uses kernel namespaces (`unshare`/cgroups) for network, mount, PID, and IPC isolation.
- **macOS & Windows (Tier 2 — Best-Effort):** On macOS and Windows, isolation is best-effort process-level (env allowlisting, temp directories, timeouts, loopback guards)—hardware/kernel network isolation is **not** guaranteed. Use Linux or containerized CI runners for strict isolation.
- **Network Disabled by Default:** Sandboxed execution and sidecar builds disable networking by default (`--allow-network` to opt in).
- **Redaction Limits:** Fail-closed in-memory redaction strips known secret formats before disk writes to `.gograft/cases/`, `.gograft/reports/` (gitignored by `gograft init`), mismatch artifacts, and terminal mismatch output, but **does not guarantee zero leakage** of every possible custom or unstructured sensitive value.
- **Fail-Closed Verification (`v0.2.2`):** Verification commands enforce real execution via `internal/origrunner/` (ADR-011) and fail closed when inputs, targets, or runners are missing—never emitting placeholder data. `bench` measures original + Go (or Go-only when unconfigured); `fuzz` runs differential fuzzing with redacted `--promote-findings`; `profile` runs real `cProfile` / `--cpu-prof` / `pprof`; `lift` re-verifies in an isolated copy (`F8`); `gate`/`verify`/`approve` enforce clean-tree & real HEAD SHA (`F9`, `P1.6`); `gograft go` / MCP `hotpath` are reconnected to real `diff`, `fuzz`, `bench`, and `gate` (`P1.7`, with `EnableShadow` still fail-closed — run `gograft shadow` separately). Evidence requires `profile_version: "1.2.0"` for both `replay` and `full`. Critical P1.9 audit findings (`A-01`–`A-10`) are fixed.

See [SECURITY.md](SECURITY.md) for the full threat model and vulnerability reporting.

---

## Documentation

- [Features & Use Cases](docs/features.md) · [Milestone Roadmap (v0.2.2+)](docs/roadmap.md)
- [Installation & Cosign Verification](docs/install.md) · [Packaging & Releases](docs/packaging.md)
- [User Guide](docs/USER_GUIDE.md) · [Hot-Path Sidecars](docs/hotpath.md) · [Whole-App Migrations](docs/whole-apps.md)
- [Architecture](docs/architecture.md) · [Semantic Pitfalls](docs/pitfalls.md) · [FAQ](docs/faq.md) · [Privacy](docs/privacy.md)
- [STATUS.md](STATUS.md) · [CHANGELOG.md](CHANGELOG.md) · [CONTRIBUTING.md](CONTRIBUTING.md) · [GOVERNANCE.md](GOVERNANCE.md) · [License (Apache-2.0)](LICENSE)

---

<p align="center">Crafted with ❤️ and ☕ in Cairo.</p>
