# docs/api/ — Bruno Collection Conventions

The Bruno collection (`docs/api/`) is the API test suite for the Konsulin
gateway. This guide explains how the collection is structured, how requests
reach their targets, and how to run it.

## Two Access Modes

The collection talks to two different servers:

| Mode | Base URL | Used by |
|---|---|---|
| Gateway (API) | `APP_BASE_URL` (default `http://localhost:3200`) | Everything except `fhir/seed/*` — auth, patient/practitioner journeys, payment, schedules, webhooks, ownership-violation, `fhir/admin/*`, `fhir/cleanup/delete-organization` |
| Direct Blaze (FHIR) | `BLAZE_BASE_URL` (default `http://localhost:8080`) | All `fhir/seed/*` requests — utility seeding only |

Seeds PUT directly to Blaze and carry **no auth headers**: Blaze is a
development FHIR server with no authentication, so nothing to send. The
gateway is not involved for these requests.

## Why Seeds Bypass the Gateway

Seeds are environment setup, not gateway behavior under test. Writing them
through the gateway would require a Superadmin RBAC entry (GET/POST/PUT) for
every seeded resource type — a policy line per seed. Seeding directly to Blaze
keeps `resources/rbac_policy.csv` about real API capabilities and lets the seed
chain mirror the checkout data without policy inflation.

This also means gateways business rules are **deliberately bypassed** for
seeds: e.g. `seed-invoice.yml` writes an Invoice without the gateway's
`ensurePreconditionsValid` precondition check. The journeys that exercise the
payment flow test those rules for real.

## Environment Variables

| Variable | Meaning | Example |
|---|---|---|
| `APP_BASE_URL` | API gateway base (health-checked before the run) | `http://localhost:3200` |
| `BLAZE_BASE_URL` | Blaze FHIR base for direct seeds and cleanup | `http://localhost:8080` |
| `SUPERADMIN_API_KEY` | Gateway API key for `fhir/admin/*`, `cleanup/delete-organization` | set in `docs/api/.env` (CI: `CI_SUPERADMIN_API_KEY` environment secret) |
| `ORGANIZATION` | Boot organization name | `organization-name` |
| `MAILINATOR_BASE_URL` | Mailbox API base for the magic-link inbox poll; unset = real Mailinator API | `http://localhost:8081/magiclink/api/v2` (CI stub) |

`docs/api/.env` holds these (untracked; `.env.example` is the template).
`scripts/bru-run.sh` loads it without executing shell and exports the vars —
`{{process.env.X}}` interpolation in requests resolves from that export.
`BLAZE_BASE_URL` falls back to `http://localhost:8080` in the script even when
the `.env` lacks it.

### Magic Link and the CI Stub

Magic links no longer travel through `HOOK_URL`: the backend enqueues the
gateway's `send-magiclink` listing on the automation party, and the gateway
delivers it as a sealed `ks-delivery` envelope. A federated local run therefore
needs **both** the gateway **and** the CI stub — the gateway alone delivers the
sealed envelope, and only the stub turns it back into a readable mailbox.

The stub (`scripts/ci/stub/`) exposes:

- a Mailinator-shaped mailbox API under `/magiclink/api/v2` — set
  `MAILINATOR_BASE_URL=http://localhost:8081/magiclink/api/v2` so the Bruno
  inbox poll reads from it;
- a provider receiver at `/provider/invoke` that handles the signed
  `ks-delivery` payload.

The `send-magiclink` listing must be enlisted at the stub's
`/provider/invoke` using the `PROVIDER_*` credentials
(`PROVIDER_PARTY_ID`, `PROVIDER_GATEWAY_JWKS_URL`, `PROVIDER_ENC_PRIVATE_KEY`,
`PROVIDER_REPLY_ENC_PUBLIC_KEY`) emitted by
`scripts/ci/gateway-bootstrap.sh`. Without enrolment the delivery is dropped
and the journey bails at "Consume Code" with an empty inbox.

## Running the Suite

The canonical entrypoint is the repo script, not `bru run` alone:

```bash
bash scripts/bru-run.sh            # local: SKIPs if the API is down
bash scripts/bru-run.sh --required # gated: FAILS if the API is down
bash scripts/bru-run.sh --required --skip-cleanup
                                   # gated runs (pre-push hook, CI): full
                                   # journey, no chained teardown
```

Flow per run:

1. Refuse tracked `.env`; load/export collection env.
2. Health-check `${APP_BASE_URL%/}/health` (HTTP 200, build info).
3. `cd docs/api && bru run --bail` — collection runs its `setNextRequest`
   chain linearly; `--bail` stops at the first failed assertion. When run with
   `--skip-cleanup` (or any `--tag`), `--env-var skipCleanup=true` is passed so
   the journey ends at `Admin: Update Questionnaire` without the chained
   teardown.
4. Always run `scripts/bru-cleanup.sh` (via `bash`, non-fatal) — a
   Blaze-direct sweep that deletes the fixed-id seeds and anything referencing
   them, so a failed run never leaves seed litter.

Run from anywhere — `bru-run.sh` resolves its own dir before any `cd`.

## The Seed Chain

The suite entry is the Organization seed, not the auth chain: the fhir folder
carries `seq: 1` (auth is `seq: 2`), so the runner's first request is
`fhir/seed/seed-organization.yml` (`Organization/seed-clinic`). It captures
`organizationId` and chains into "Send Magic Link"; after the auth flow
finishes, "Set Active Role" resumes the seed chain at `seed-location`.

`fhir/seed/folder.yml` chains 10 fixed-id, idempotent PUTs (Blaze ignores
client-supplied ids on POST, so PUT is required for deterministic ids), split
by the auth flow in between:

`seed-clinic` (Organization, entry) → [auth chain] → `seed-location` → `seed-hs`
(HealthcareService) → `seed-role` (PractitionerRole) → `seed-schedule` →
`seed-wellbeing` (Questionnaire) → `seed-soap` → `seed-protocol`
(PlanDefinition) → `seed-study` (ResearchStudy) → `seed-invoice`.

The SOAP questionnaire is deliberately `seed-soap`, never `soap`: a dev Blaze
may hold the real SOAP questionnaire and the suite must not overwrite it.
Slots are not seeded — free time is computed dynamically. The Practitioner and
Patient identities come from the auth magic-link flow, not from seeds. The
magic-link request values its `organizationId` from the seeded org var
(`{{organizationId}}` = `seed-clinic`), so a fresh Blaze always has the
Organization before any PractitionerRole is created.

## Content-Type

The gateway rewrites POST/PUT `Content-Type` to `application/fhir+json`
internally, so gateway requests need no explicit header. Direct-Blaze seeds
inherit the folder-level `Content-Type: application/fhir+json` declared in
`docs/api/fhir/folder.yml`. Blaze accepts plain `application/json` writes too,
but the folder-level header keeps direct writes byte-identical to
gateway-proxied ones and feeds the fhir folder's "responses are well-formed"
test — keep it when editing seed requests.

## Gateway-Dependent Requests

The federation gateway (`github.com/konsulin-care/gateway-sdk-go`, the
Konsulin-hosted service the backend enrolls with) is **closed source**. A
collaborator without gateway access, or any local run with `APP_GATEWAY_URL`
unset, must still be able to push — so the journey never links to a request
that needs the gateway. The journey advances only through
`bru.runner.setNextRequest`, so an unlinked request simply never runs.

These requests carry the `gateway` tag instead of `PR` and are **not** part of
the journey:

| Request | File | Needs |
|---|---|---|
| `Handle Appointment Payment` | `organizations/payments/appointment-payment.yml` | Gateway seller-mode payment create |
| `Patient: Verify Appointment Booking` | `fhir/patient/update-appointment-status.yml` | State produced by the payment above |
| `Patient: Verify Slot Booking` | `fhir/patient/verify-slot-booking.yml` | State produced by the payment above |
| `Create Service Payment` | `organizations/payments/create-service.yml` | Gateway listing/payment create |

Without a gateway these endpoints answer `503` with `dev_message`
`GATEWAY_NOT_CONFIGURED` (and `GATEWAY_NOT_ENROLLED` before the party is
enrolled), never a generic 500 — see `gateway.MapError`.

Running the appointment sub-chain by hand: with `APP_GATEWAY_URL` set and this
party enrolled, run `Patient: Book Appointment` first (it captures `slotId` and
`appointmentId`), then select `Handle Appointment Payment`. The sub-chain links
payment → verify appointment → verify slot and ends with
`setNextRequest(null)`, so it cannot fall back into the journey. The slot
reservation (`busy-tentative`) and appointment `pending` transitions are also
covered by Go unit tests, which run without a gateway.

## Related Files

- `docs/api/fhir/folder.yml` — fhir folder auth modes and chain overview
- `scripts/bru-run.sh`, `scripts/bru-cleanup.sh` — run gate and litter sweep
- Root `AGENTS.md` — project orientation; `docs/AGENTS.md` — doc index
