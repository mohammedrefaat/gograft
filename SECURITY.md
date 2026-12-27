# Security Policy

## Threat Model

`gograft` operates at the boundary between legacy applications and modern Go implementations, frequently orchestrated by autonomous AI coding assistants. Because migration involves executing tests, capturing runtime payloads, and inspecting source trees, the security model is built around defense-in-depth and fail-closed safety defaults.

### Core Security Controls

1. **In-Memory Redaction (`internal/redactor`)**
   Sensitive credentials (Authorization headers, session cookies, API tokens, JWTs, PEM private keys, cardholder data, emails) are detected and substituted in memory prior to persistence. If a payload cannot be parsed or a high-confidence secret appears in an unexpected field, the case is **dropped** and recording fails unless `--unsafe-allow-unredacted` is explicitly passed. This is a core-owned control — no external adapter may disable or bypass fail-closed redaction.

2. **Format-Preserving Substitution**
   Redacted values preserve data shapes and syntactic validity (e.g., test BINs with Luhn validity, synthetic emails on reserved domains, tokens with matching length and prefix) to avoid breaking test logic while ensuring real secrets never hit disk. Fields the original validates against real data (signatures, MACs) are marked `unreplayable` and excluded, not faked.

3. **No-Network Sandboxing (`internal/sandbox`)**
   Application execution occurs within restricted sandbox boundaries:
   - **Linux (Tier 1):** Native kernel namespaces (`CLONE_NEWNET`, `CLONE_NEWNS`, `CLONE_NEWPID`) with `bubblewrap` (`bwrap`) fallback where unprivileged user namespaces are restricted. Full kernel-enforced network and filesystem isolation.
   - **macOS & Windows (Tier 2):** Best-effort process runner using an environment allowlist, temporary directory isolation, timeout/process-group termination, and proxy variables directed to invalid sinks. Prints an explicit warning: `[WARN] Sandbox running in best-effort mode`.
   - Network isolation is on by default (`--allow-network` to opt in), with environment variable allowlists, ephemeral directories, and CPU/time/memory limits enforced on all platforms.
   - See [ADR-001](docs/decisions/adr-001-sandbox-backend.md) for the full decision record.

4. **Local-Only & Zero-Telemetry**
   All operations, state files, and evidence remain strictly local. No usage telemetry, metrics, or logs are transmitted across the network. `gograft mcp` speaks `stdio` only — no network listener is opened.

5. **Human-Only Privileged Actions**
   Destructive and routing-altering operations (`approve`, `promote`, `lift`, cutover) are strictly restricted to interactive CLI commands and are **never** exposed via the MCP protocol. The MCP server enforces the state machine: an agent cannot skip a gate or promote unverified code.

6. **Prompt-Injection Mitigation**
   Payloads retrieved via MCP tools (`inspect_unit`, `verify_diff`) are truncated, stripped of terminal control characters, and enclosed in explicit boundary delimiters with a warning that the data is untrusted. This lowers risk without removing it — the primary control is that no MCP tool can promote, lift, or change routing.

7. **External Adapter Threat Model**
   External adapters are executables running with the user's privileges. They are installed explicitly (never downloaded automatically), checked against a pinned SHA-256 checksum, and limited to the capabilities they declare (`read_repo`, `run_original`, `network`). The core refuses any action an adapter did not declare. `pkg/adapterkit` never exports `Redactor` or `ShadowPolicy` — these remain internal core concerns.

8. **Atomic State & Local Leases**
   Unit state files are written atomically (temp file → `fsync` → rename) under an OS file lock. Agent leases are time-bounded and stored in the gitignored `.gograft/local/` directory; an expired lease returns the unit to Ready, ensuring a crashed agent never permanently blocks a migration. See [ADR-002](docs/decisions/adr-002-cross-machine-claims.md).

---

## ⚠️ Trust-the-Repo Warning

> [!WARNING]
> **Only execute `gograft` in repositories and environments you trust.**
>
> Recording behavioral fixtures, differential fuzzing, and analyzing legacy applications may execute local build scripts, tests, and binaries associated with the target codebase. While `gograft` enforces process timeouts, environment allowlists, and sandboxing restrictions, it is **not** an arbitrary code sandbox against malicious repository contents. Never run `gograft` on untrusted or uninspected third-party repositories without dedicated containerization.
>
> On macOS and Windows, kernel-level network isolation is not available without virtualization. Ensure the repository is trusted, or use Linux / CI for sandbox-critical workflows.

---

## Security Checklist (`gograft doctor`)

The built-in `gograft doctor` command checks for common security misconfigurations:

- Committed secrets in the workspace
- `.gitignore` coverage of `.gograft/local/` and raw captures
- Unsafe flags (`--unsafe-allow-unredacted`, `--allow-side-effects`)
- Adapter checksum validity

Run `gograft doctor` after `gograft init` and before publishing any pull request.

---

## MCP Server Security Boundary

<!-- BEGIN GENERATED: mcp-tools -->
The MCP server (`gograft mcp`, `stdio` only) exposes **15 tools** (agent-accessible):

| Tool | Access | Purpose |
| :--- | :--- | :--- |
| `status` | Agent | Show migration progress, next unit in dependency wave order, active leases, and blockers. |
| `claim_unit` | Agent | Take a Ready migration unit with a time-bounded local lease in .gograft/local/. |
| `inspect_unit` | Agent | View original source code, sanitized sample cases, detected traps, and constraints for a unit. |
| `record_cases` | Agent | Run the original application, apply fail-closed redaction, and save sanitized cases into .gograft/cases/. |
| `verify_diff` | Agent | Replay recorded behavioral cases against the ported Go implementation and return PASS or top sanitized mismatches. |
| `run_gate` | Agent | Run the full quality gate pipeline (toolchain checks, error-paths, and API compatibility) and generate commit-tied evidence. |
| `mark_verified` | Agent | Advance unit to Verified state. Strictly rejected unless valid commit-tied evidence exists for the target commit SHA. |
| `handoff` | Agent | Write HANDOFF.md with workspace state, progress, and next steps for the next session or reviewer. |
| `analyze` | Agent | Analyze codebase dependencies and view topological migration wave ordering (read-only). |
| `profile` | Agent | Profile legacy execution and rank candidate hot functions for migration (read-only). |
| `bridge` | Agent | Scaffold strangler sidecar bridge, manifest, and client wrappers (only writes generated scaffold files). |
| `hotpath` | Agent | Execute guided hot-path porting pipeline up to the human boundary; strictly stops before approval (Rule R-1). |
| `fuzz_bench` | Agent | Run differential fuzz testing or latency/throughput benchmarking against recorded cases and target. |
| `shadow_status` | Agent | Inspect front door shadow mode execution metrics, request counts, and mismatch logs (read-only). |
| `audit_code` | Agent | Run Go security audit rules (read-only) and return sanitized findings for a unit or directory. |

**Not exposed via MCP (CLI-only, Execution Rule 4):**

- `approve`: Human sign-off and state advance to Approved
- `promote`: Front-door routing table cutover
- `lift`: Retirement of original codebase and fallback bridges
- `routing`: Manual routing overrides
- `toggle_shadow`: Live traffic shadow activation
- `kill_switch`: Kill-switch override and emergency fallback engagement
<!-- END GENERATED: mcp-tools -->

---

## Shadow Mode Security

Shadow mode (`GOGRAFT_MODE=shadow`) runs the Go handler beside the original on real requests. Security controls:

- Only idempotent requests (`GET`, `HEAD`) are shadowed by default
- Non-idempotent shadowing requires `--allow-side-effects` with an explicit warning
- Shadow diffs are redacted in memory before being appended to `shadow_mismatches.jsonl`
- A bounded worker pool prevents unbounded resource consumption; overflow is dropped and counted

---

## Security Engine (`internal/audit`) & Legacy Secrets

See [ADR-006](docs/decisions/adr-006-security-engine-scope.md) and [ADR-008](docs/decisions/adr-008-gate-profile-staging.md) for the full scope and staged rollout:

- **Scope & limits:** `gograft audit` and the `security` gate check complement (do not replace) `gosec`, `staticcheck`, `govulncheck`, CodeQL, and Semgrep. Every finding carries a `confidence` (`high`/`medium`/`low`). `gograft` does not claim zero false positives and does not maintain its own vulnerability database.
- **No `--fix` over MCP:** `audit_code` is strictly read-only and wraps output through `sanitize.WrapUntrusted`.
- **Two-phase legacy secrets handling:**
  - `v0.2.0` (S8a): `gograft audit secrets`, `doctor`, `init`, and `record` warn on detected secrets (`file:line` and kind only — never the secret value).
  - `v0.3.0` (S8b): `gograft view build` creates a best-effort redacted view. Because an agent with direct disk access can still read originals, the real boundary is running the agent inside a container/VM that mounts only the redacted view.
- **Verification-truth & redaction hardening (`v0.2.2`):**
  - Replay, diff, fuzz, bench, profile, and scorecard writes plus terminal/CI mismatch outputs use a shared fail-closed redacting writer (`internal/redactor/writer.go`); `gograft init` adds `.gograft/reports/` to `.gitignore`.
  - Redaction covers `Input.Files`, `ExpectedOutput.ErrorMessage`, `Effects`/`ExpectedOutput.Effects`, `map[string]string`, `[]string`, `[]byte`, single-line JSON-escaped PEM keys, and bracketed log prefixes (`A-07`–`A-09`).
  - CLI adapter sandboxing never enables `AllowNetwork` from case `Input.Env` (`A-06`).

---

## Reporting a Vulnerability

We take the security of `gograft` seriously. If you discover a vulnerability or potential security concern:

1. **Do not disclose the issue publicly** via GitHub issues, discussions, or social media.
2. Send an email with details and reproduction steps to the maintainers or open a private security advisory through [GitHub Security Advisories](https://github.com/mohammedrefaat/gograft/security/advisories).
3. Include:
   - A description of the issue and potential impact
   - Minimal steps or fixtures to reproduce
   - Any proposed remediations or patches
4. You will receive an acknowledgment within **48 hours**, followed by updates on triage and mitigation timelines.
