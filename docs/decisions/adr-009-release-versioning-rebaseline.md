# ADR-009: Release Versioning Strategy (`v0.x` Series — Amended)

* **Status:** Resolved (Amended 2026-12-26)
* **Date:** 2026-11-29 (Amended: 2026-12-26)
* **Deciders:** Mohammed Refaat / gograft core team

---

## 1. Context & Problem Statement

The `gograft` Go module path is `github.com/mohammedrefaat/gograft` (without a `/v2` major-version suffix).

Under Go's semantic import versioning rules, any `v2+` tag on a module without a `/v2` path suffix is rejected by the Go toolchain and module proxy for `go install github.com/mohammedrefaat/gograft/cmd/gograft@latest` and `go get` resolution.

### 2026-12-26 Amendment Context
The original 2026-11-29 decision referenced a `v1.x` product release series (`v1.1.0`, `v1.2.0`, `v1.3.0`) under the assumption that `v1.0.0` had already been tagged. In reality, published repository git tags follow the **`v0.x` series** (`v0.1.0`, `v0.1.1`, `v0.1.2`, `v0.2.0`, `v0.2.1`). Rather than jumping prematurely to `v1.x` while shipping the Phase 0 verification-truth fix release (ADR-010), product releases follow the existing `v0.x` tag sequence.

---

## 2. Decision

1. **Keep the module path as-is:** `github.com/mohammedrefaat/gograft` (do **not** add `/v2`).
2. **Follow existing `v0.x` product release tags:**
   - Latest published tag: **`v0.2.1`**.
   - **Next release: `v0.2.2`** — Phase 0 verification-truth and fail-closed fix release (ADR-010, Findings F1–F7).
   - Subsequent releases continue sequentially on `v0.x` until `gograft` is ready for a deliberate `v1.0.0` milestone.
   - Never jump to `v2+` tags without a separate major-module-path ADR.
3. **Decouple internal contract versions from product release tags:**
   - Evidence `profile_version` (bumped from `"1.1.0"` to `"1.2.0"` per ADR-010, previously introduced in ADR-008) is independent of the product release version (`v0.2.2`).
   - Evidence `schema_version` (`"v2"`, `schemas/v2/`) is likewise versioned independently of product release tags.
   - `schemas/v1/` remains frozen and untouched.

---

## 3. Alternatives Considered

### Alternative A: Bump module path to `github.com/mohammedrefaat/gograft/v2`
- **Rejected:** Requires rewriting every internal Go import path across the repository and breaking all `pkg/adapterkit` consumers.

### Alternative B: Jump product tags from `v0.2.1` to `v1.1.0` (original 2026-11-29 plan)
- **Superseded (2026-12-26):** Creates a discontinuity from actual `v0.x` git tags and implies post-1.0 stability before Phase 0 verification-truth fixes and Phase 1 real execution runners ship.

---

## 4. Consequences

### Positive
- `go install github.com/mohammedrefaat/gograft/cmd/gograft@latest` continues resolving cleanly along the existing `v0.x` tag sequence (next: `v0.2.2`).
- No breaking import path churn for `pkg/adapterkit` or internal packages.
- Internal contract versions (`profile_version`, `schemas/v2/`) can bump fail-closed (e.g., ADR-010's `"1.2.0"`) without distorting product release numbers.

### Negative / Neutral
- A regression test (`cmd/gograft/version_guard_test.go`) guards against accidental introduction of `v2.x` product-version strings.
- Earlier ADR/plan documents that used `v1.1.0` / `v1.2.0` / `v1.3.0` as product release labels (e.g., ADR-008) should be read as historical labels; product tags follow `v0.x` starting from `v0.2.2`.
