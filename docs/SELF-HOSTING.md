# Self-Hosting the Konsulin Backend

This guide has three parts: running the backend independently, connecting it to the Konsulin federation gateway, and the federated listings the backend expects.

## 1. Host independently (standalone)

In standalone mode the backend runs on its own: `APP_GATEWAY_URL` is empty and every `APP_PARTY_*` variable is ignored. No federation party is enrolled and no gateway calls are made.

### Prerequisites and local setup

Requirements:

- [mise](https://mise.jdx.dev) (installs the pinned Go, golangci-lint and lefthook versions)
- Docker and Docker Compose
- Git

```bash
# Install pinned tooling and git hooks
mise install

# Prepare .env and local prerequisites
mise run setup

# Start dependencies (PostgreSQL, Redis, Blaze, SuperTokens)
mise run stack

# Run the HTTP server
mise run dev
```

The manual equivalents are `cp .env.example .env`, `docker compose up -d`, and `go run ./cmd/http`. `.env` is the single source of truth for both the backend and `docker compose`.

### Baseline environment

For local development the minimum `.env` values are:

- `APP_ENV=local`
- `APP_JWT_SECRET` — at least 32 characters
- `SUPERADMIN_API_KEY` — key for the superadmin magic-link endpoint
- `REDIS_PASSWORD` — matches `docker-compose.yml` (`redispass` by default)

Any non-dev deployment (`APP_ENV` outside `local`/`dev`/`development`/`test`) additionally requires:

- `SUPERTOKEN_API_KEY`
- `APP_JWT_SECRET`
- `REDIS_PASSWORD`

`APP_SUPERTOKEN_KONSULIN_DASHBOARD_ADMIN_EMAIL` is functionally required for superadmin dashboard provisioning. Leave all `APP_GATEWAY_URL` and `APP_PARTY_*` values empty for standalone mode. See [`.env.example`](../.env.example) for every variable and its default.

### What degrades without federation

Standalone mode is fully supported, but gateway-dependent features degrade or are unavailable:

- **Magic links**: the `send-magiclink` listing is not reachable. Email magic links fall back to SuperTokens' built-in email sender; WhatsApp/phone magic-link login is disabled (email-only contact method, and phone login answers `503` `GATEWAY_NOT_CONFIGURED`).
- **Researcher invites**: lookup and registration still work, but the invite magic link cannot be delivered through the gateway. A delivery failure is logged and the invite answers `invited=false` with HTTP `200`; the researcher receives no invite email.
- **Chatwoot sync**: the `modify-profile` sync is skipped. Profile updates still succeed, but no Chatwoot contact is created or updated.
- **Webhooks and services**: `/hook/*` aliases and `/services/*` routes answer `503` with `dev_message` `GATEWAY_NOT_CONFIGURED`.
- **Provider notifications**: `notify-provider` is skipped with a log entry. Paid appointment settlement still completes; the practitioner notification is not sent.
- **Federation pepper**: no sealed `federation-pepper` fetch happens. Peppered hashes/user references come from the manual `APP_PEPPER` environment variable; without it, peppered operations fail closed.
- **Referrals and research exports**: referral routes (`/referrals/*`) and cross-party research export routes (`/research/requests`, `/federation/research/exports*`) answer `503` with `dev_message` `GATEWAY_NOT_CONFIGURED`.
- Other gateway-backed routes (payments, federation callbacks/deliveries) likewise answer `503` `GATEWAY_NOT_CONFIGURED`.

## 2. Connect to the Konsulin federation

Connecting this backend as a federation party enables the gateway-backed flows: magic-link delivery through the automation party (including WhatsApp), researcher invites, Chatwoot profile sync, practitioner payment notifications, marketplace service invocations, referrals, research exports, and the post-enrollment sealed federation pepper fetch.

Onboarding is operator-approved. The Konsulin operator creates your party and issues a single-use enrollment token. You generate keys locally; they never go in files or chat.

### Ask the operator for

- `APP_GATEWAY_URL` (https)
- `APP_PARTY_ID`
- `APP_PARTY_ENROLLMENT_TOKEN` (single-use; expiry TBD with the operator)
- `APP_AUTOMATION_PARTY_ID`

### Register the party with the gateway

Registration is operator-only (`POST /v1/admin/parties`). Two of the values come from this deployment, not from the operator. Both are deployment facts, not environment variables: they derive from your public host plus `APP_ENDPOINT_PREFIX` and `APP_VERSION`.

- `endpoints.health` — `https://<backend-public-host>/health`. Root liveness: unversioned, unauthenticated, must answer 2xx. The gateway probes it with a single `GET` (no path suffix) before minting approvals and before treating webhooks as deliverable, so a wrong value breaks referrals, not just monitoring.
- `endpoints.callbacks` — `https://<backend-public-host>/api/v1/federation/events`. The inbound federation callback: it receives the gateway's `ks-event+jwt` events (`settlement-notification`, `service-result`, `payment-required`, `service-receipt`). The gateway POSTs to this URL verbatim and appends no path, so register the full path. It follows `APP_ENDPOINT_PREFIX` (default `api`) and `APP_VERSION` (default `v1`); change either and the registered URL changes with it. Per-listing invocation endpoints (`/api/v1/federation/deliveries/{listing}`) belong to the listing's `endpoint_url` when you enlist, not to this map.

```bash
curl -X POST "<gateway-url>/v1/admin/parties" \
  -H "Authorization: Bearer <adminJwt>" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: create-party-ksln-be-$(date +%s)" \
  -d '{
    "org_name": "Konsulin Backend",
    "org_identifier": "ksln-be",
    "tier": "konsulin",
    "endpoints": {
      "health": "https://<backend-public-host>/health",
      "callbacks": "https://<backend-public-host>/api/v1/federation/events"
    }
  }'
# 200 {"party_id": "...", "state": "awaiting_key"}
```

- `Idempotency-Key` is required on the create call; the admin token comes from `POST <gateway-url>/v1/admin/login`.
- `tier` is `konsulin` (every non-study capability at enroll) or `authorized` (no `listing:enlist`, which breaks the federation-pepper fetch and listing enlistment).
- Both URLs must be public `https`: the gateway rejects non-https and private, loopback or metadata hosts at create time (`invalid_endpoint`), so a local `http://localhost` URL cannot be registered.

Next step: issue the single-use token with `POST <gateway-url>/v1/admin/parties/{party_id}/enrollment-token` and deliver it out of band as `APP_PARTY_ENROLLMENT_TOKEN`. The backend redeems it at boot; remove it from Coolify afterwards (see the Coolify flow below).

### Coolify flow

1. Locally run `mise run gateway --init`. Copy the two private keys (`APP_PARTY_PRIVATE_KEY`, `APP_PARTY_ENC_PRIVATE_KEY`) straight into Coolify. Keys print to stdout only.
2. Request the operator values above.
3. In Coolify set `APP_ENV=production`, an `https://` `APP_GATEWAY_URL`, the party ID, enrollment token, automation party ID and the remaining variables from `.env.example`.
4. Deploy. Then put the Coolify env in a temporary file, run `mise run verify <file> --federation`, and delete the file. Remove `APP_PARTY_ENROLLMENT_TOKEN` from Coolify once enrollment succeeded.

Plain-http gateway URLs fail in any non-dev `APP_ENV`, production included.

### Environment variables for federation mode

Federation mode is on when `APP_GATEWAY_URL` is non-empty; leaving it empty runs the backend standalone with every `APP_PARTY_*` variable ignored. `mise run verify <file> --federation` enforces the rules below offline.

Required:

- `APP_ENV` — `production` in a deployment. A dev-like value relaxes the https rule and the secret checks.
- `APP_GATEWAY_URL` — gateway base URL; `https://` outside a dev-like `APP_ENV`.
- `APP_PARTY_ID` — the `party_id` returned by the create call.
- `APP_PARTY_PRIVATE_KEY` — Ed25519 seed; printed once by `mise run gateway --init`.
- `APP_PARTY_ENC_PRIVATE_KEY` — base64 raw 32-byte X25519 key; opens sealed envelopes.
- `APP_AUTOMATION_PARTY_ID` — from the operator.
- Non-dev baseline, required by any deployment: `APP_JWT_SECRET`, `REDIS_PASSWORD`, `SUPERTOKEN_API_KEY`.

First startup only:

- `APP_PARTY_ENROLLMENT_TOKEN` — single-use. The backend redeems it at boot and retries in the background until the party is enrolled. Remove it from Coolify once enrollment succeeds; an expired token needs an operator reissue.

Optional:

- `APP_PARTY_NEXT_PRIVATE_KEY`, `APP_PARTY_NEXT_ENC_PRIVATE_KEY` — the next keypair, read only by `party rotate`.
- `APP_PEPPER` — manual fallback for the federation pepper; the sealed `APP_DATA_DIR/federation-pepper.jwe` takes precedence and `APP_DATA_DIR` must be a persistent volume (see below).
- `APP_ENDPOINT_PREFIX` (default `api`) and `APP_VERSION` (default `v1`) — they build the callback path. Changing either changes the registered `endpoints.callbacks` URL, so update the party registration in step.

### Reading verify output

`mise run verify` checks whether the given `.env` can boot the system. Only `FAIL`/`WARN` lines and the exit status are verification results.

Lines like `[env] X is not set; using its built-in default` are informational: the variable has a default and the env did not override it.

Optional variables and their defaults:

- `APP_RBAC_POLICY_PATH`: `resources/rbac_policy.csv`
- `APP_ORGANIZATION_NAME`: `PT Teman Konsulin Sejawat`
- `APP_DATA_DIR`: `./data`
- `APP_AUTOPUBLISH`: `false`
- `APP_RESEARCH_EXPORT_MAX_BYTES`: `52428800`
- `APP_RESEARCH_PSEUDONYM_KEY`: empty, which disables the databank
- `APP_RESEARCHER_LOOKUP_RATE_LIMIT`: `30` (requests per caller per minute)
- `APP_RESEARCHER_INVITE_RATE_LIMIT`: `10` (requests per caller per minute)

`APP_JWT_SECRET` should be at least 32 characters.

### Persistent data

`APP_DATA_DIR` (image default `/app/data`) holds:

- `federation-pepper.jwe`: refetched at startup.
- `research.db`: not recoverable if lost. Back it up.

Mount a persistent volume there, owned by uid 1000 (the non-root `app` user). Boot fails naming `APP_DATA_DIR` if it is not writable.

### Commands

See `cmd/party` (`keygen`, `enroll`, `verify`, `rotate`, `enlist`) for the party CLI.

## 3. Federated listings

The backend calls federation webhooks through one mode-agnostic invoker and reacts to the outcome the gateway reports. The **provider sets the mode on the listing** — with `party enlist --mode sync|async` or the n8n Create Listing node — and the **backend follows that mode**; it does not choose sync or async itself. A listing whose provider-configured mode contradicts what the backend needs produces gateway errors (for example, `409 GW-HOOK-010` listing mode mismatch). The backend warns at startup when a listing it needs an inline reply from (`modify-profile` on the automation party, or any `federation-pepper` listing) is configured `async`.

| Listing | Provider | Mode | Backend caller | Purpose | Effect when missing |
|---|---|---|---|---|---|
| `send-magiclink` | automation party | `async` | Auth magic-link delivery (login) | Deliver a passwordless magic link to the user (email or WhatsApp) | Falls back to SuperTokens' built-in email sender; WhatsApp/phone login unavailable in standalone |
| `notify-provider` | automation party | `async` | Payments settlement | Notify the practitioner that an appointment was paid | Skipped with a log; payment settlement still completes |
| `interpret` | automation party | `async` (result via `service-result`) | Services / assessment invocation | Run interpretation; the result is delivered asynchronously through the `service-result` callback | Invocation fails; no result is produced |
| `modify-profile` | automation party | `sync` | Users omnichannel profile sync | Chatwoot contact sync (create/update contact) | Sync skipped; profile updates still succeed |
| `update-avatar` | automation party | `sync` | Services API (`/api/v1/services/automation/update-avatar`) | Update the user's avatar through the automation flow | Avatar update request unavailable/fails |
| `send-wa-link` | automation party | `sync` | Services API, superadmin only (`/api/v1/services/automation/send-wa-link`) | Send a WhatsApp link for the superadmin flow | Request unavailable/fails |
| `federation-pepper` | Konsulin operator party | `sync` | Federation startup pepper fetch (after enrollment) | Fetch the sealed federation HMAC pepper used for peppered user references | Keeps the manual `APP_PEPPER` fallback; without it peppered operations fail closed |
