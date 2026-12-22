# test/ — Agent's Guide

The `test/` tree owns every automated API verification. The HTTP contract
itself lives in `docs/api/`; behaviour is proven here, in Go.

## Three tiers

| Tier | Location | Dependencies | Runs in |
|---|---|---|---|
| Unit | `internal/...` `_test.go` files | none (in-process) | every commit and PR |
| API scenario | `test/api/` (root module) | none, no Docker | pre-push and PR |
| Live e2e | `test/e2e/` (nested module) | Docker + testcontainers | PR check and on demand only |

### Unit

Plain `go test` packages under `internal/`. No HTTP stack, no containers.

### API scenario

`test/api/` boots the real chi router, middleware chain and Casbin policy
(`resources/rbac_policy.csv`) through `internal/testkit/harness`. External
services are replaced by in-process fakes:

- SuperTokens sessions: `internal/testkit.SessionReader`, selected by the
  test-only `X-Test-Identity` header. A nil reader always falls back to the
  real SuperTokens reader, so production paths are unchanged.
- Redis: `miniredis`.
- Blaze: `internal/testkit/blazefake` (recording by default, strict in the
  harness).
- Gateway webhook client, gateway status and magic-link sender:
  `internal/testkit` doubles.

These tests never need Docker and run with `-race -shuffle=on`.

### Live e2e

`test/e2e/` is a **nested Go module** (`test/e2e/go.mod`). It starts postgres,
the SuperTokens core, Blaze and redis on dynamic ports with testcontainers,
builds and runs the real `./cmd/http` binary, and reads magic-link codes
directly from the SuperTokens core. Docker is optional locally: without it the
journeys skip unless `E2E_REQUIRED=1` turns that into a failure. e2e never runs
in pre-push; it runs in the CI PR check and via `mise run test:e2e`.

## Scenario catalog

| Area | Test file | Scenarios |
|---|---|---|
| Route contracts | `contract_test.go` | every `/api/v1` and `/health` route has exactly one `docs/api` request file; contracts declare no runtime scripts |
| Envelope and health | `envelope_test.go` | request id header and error envelope, CORS rejection, health and oversized body |
| Authentication | `auth_magiclink_test.go`, `auth_session_test.go` | magic-link creation and success envelope, anonymous guest token, claim rejections and response moves |
| Roles and API keys | `auth_roles_test.go`, `apikey_test.go` | passwordless email lookup, active-role switch and rejection, superadmin API-key authorisation, rejection envelope, failure limiter |
| RBAC matrix | `rbac_matrix_test.go`, `organization_roles_test.go` | policy matrix across roles and routes, organisation role contract |
| FHIR proxy transport | `fhir_proxy_forward_test.go`, `fhir_proxy_encoding_test.go` | verbatim forwarding, forced FHIR media types, unsafe paths, upstream error mapping, response encodings, fail-closed decoding |
| FHIR ownership and context | `fhir_ownership_test.go`, `fhir_context_test.go` | single-resource and bundle ownership filtering, context lookups, Communication redaction, dual identity |
| FHIR role scoping | `fhir_roles_test.go` | patient, practitioner, clinic-admin, researcher and guest scoping |
| FHIR search builders | `fhir_queries_test.go` | every typed search uses only parameters the real Blaze declares |
| Federation gateway | `gateway_gate_test.go`, `gateway_signature_test.go` | gateway guard on every route, signed callback acceptance and rejection, replay deduplication |
| Hooks and services | `hooks_test.go`, `services_test.go` | signed hook aliases, service request result readback, service discovery and invocation |
| Referrals, research, privacy | `referral_test.go`, `research_requests_test.go`, `research_exports_test.go`, `privacy_test.go` | referral workflow and rejections, research request and export contracts, privacy purge |
| ResearchStudy write rules | `research_study_post_test.go`, `research_study_put_test.go` | principal-investigator POST/PUT rules, principal-investigator transfer rejection, collaborator tag/extension mismatch (422), superadmin bypass |
| Researcher invites | `research_researchers_test.go` | researcher lookup statuses, idempotent register-or-invite, organization resolution and validation, per-route rate limits |
| Schedule and payment | `schedule_test.go`, `payment_test.go` | unavailable schedule contract, payment settlement contract |
| Rate limits and security | `ratelimit_test.go`, `security_test.go` | per-count, per-API-key and per-IP limits, no secrets in logs, metadata-only access logs, internals hidden in errors |
| Live journeys | `test/e2e/journey_*_test.go`, `app_test.go` | magic link, anonymous claim, privacy purge, patient ownership, practitioner flow, superadmin invitation, app health |
| Live capture replay | `test/e2e/capture_test.go` | recorded Blaze exchanges replayed against the live Blaze image, including capability claims |

## Conventions

1. **Name tests `Test<Endpoint>_<Scenario>_<Result>`** where the behaviour fits
   that shape, for example `TestMagicLink_Create_ReturnsEnvelope`. Journey
   tests may keep `Test<Journey>Journey`.
2. **Call `t.Parallel()`** in every scenario test. Do not parallelise tests
   that mutate process-wide environment (`t.Setenv`) or re-exec the binary.
3. **Build your own app per test** with `harness.NewApp(t)`. Never share an
   `App` between tests; each has its own miniredis, fakes and router.
4. **Use `testify`** `require` for preconditions that must hold and `assert`
   for the remaining checks.
5. **Strict fake Blaze is the default.** `harness.NewApp` starts
   `blazefake.NewStrict`, which returns 400 for undeclared search parameters,
   malformed query strings and path-style searches. Seed data with
   `app.Blaze.Seed`. Use the lenient `blazefake.New` only for transport or
   encoding scenarios that intentionally send non-FHIR traffic.
6. **Never edit goldens by hand.** The capture goldens under
   `internal/testkit/blazefake/testdata/golden` are regenerated from the live
   Blaze image with `go -C test/e2e test -run TestCaptureReplay -update`.
7. **Keep `internal/testkit` test-only.** Production code must never import
   it; depguard rejects that import outside tests and `internal/testkit`.
8. **Narrate every scenario through the `Scenario` helper.** Every top-level
   scenario test logs its name and success criteria with `harness.Scenario(t,
   name, criteria)` as the first statement of its body, before any setup. Table
   rows log their own criteria from the row's `want` fields, so each row names
   what it checks. Lift the criteria text from the assertions themselves — copy
   the expected value or the `want` field next to the check, never paraphrase
   it as prose — so the log line cannot drift from what the test asserts. The
   logged `scenario:` and `criteria:` lines are the only source of truth for a
   green run: the doc comment above a test is not printed by `go test`. The
   e2e tier has a deliberate duplicate of the helper (`test/e2e/scenario.go`)
   because `test/e2e` is a nested module that imports nothing from the root
   module, so sharing `internal/testkit/harness` would create a cross-module
   dependency.
   `harness.MissingScenarioHeaders`, driven by
   `test/api/scenario_guard_test.go`, scans Go sources and fails when a
   scenario test has no `Scenario` header or passes blank criteria, so the
   convention survives future tests.

## Lint rules for `internal/testkit`

- **depguard**: the `no-testkit-in-prod` rule denies
  `github.com/konsulin-care/konsulin-api/internal/testkit` for non-test,
  non-`test/` and non-`internal/testkit/` files.
- **dupl**: `dupl` (threshold 50 tokens) is excluded for paths matching
  `^internal/testkit/`. The fake FHIR clients are deliberately symmetric and
  the `_test.go` exclusion alone does not cover support files.
- All other linters still apply to `internal/testkit`, including `errcheck`.

## Commands

```bash
mise run test           # unit + API scenario suites
mise run test:unit      # go test -race for everything except test/api and testkit
mise run test:api       # go test -race -v -shuffle=on ./test/api/... ./internal/testkit/...
mise run test:e2e       # go -C test/e2e test -v, testcontainers (needs Docker)
mise run docs:openapi   # regenerate tmp/openapi.json from docs/api
```

Both scenario tasks pass `-v`; that verbose output is the scenario log
(`scenario:` / `criteria:` lines plus the cleanup `PASS` verdict), so there is
no JSON report or third-party formatter.

`mise run lint:mod` tidies both the root module and `test/e2e/go.mod`.

## Related files

- `docs/api/AGENTS.md` — contract-only OpenCollection source of truth
- `internal/testkit/harness/` — real-stack boot and fake identities
- `internal/testkit/blazefake/` — recording and strict fake Blaze
- `docs/AGENTS.md` — documentation index
