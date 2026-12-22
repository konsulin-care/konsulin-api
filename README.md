<p align="center" style="padding-top:20px">
 <img width="100px" src="https://github.com/konsulin-care/landing-page/raw/main/assets/images/global/logo.svg" align="center" alt="GitHub Readme Stats" />
 <h1 align="center">Konsulin API</h1>
 <p align="center">An API gateway to securely access to your personal health records</p>
</p>

<p align="center">
  <a href="https://deepwiki.com/konsulin-care/konsulin-api"><img src="https://deepwiki.com/badge.svg" alt="Ask DeepWiki"></a>
  <a href="https://github.com/konsulin-care/konsulin-api/releases"><img src="https://img.shields.io/github/v/release/konsulin-care/konsulin-api?style=flat" alt="GitHub release (with filter)"></a>
  <a href="https://github.com/konsulin-care/konsulin-api/actions"><img src="https://img.shields.io/github/actions/workflow/status/konsulin-care/konsulin-api/main.yml?style=flat" alt="GitHub Workflow Status (with event)"></a>
  <a href="https://github.com/samply/blaze"><img src="https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Fapi.konsulin.care%2Ffhir%2Fmetadata&query=%24.software.version&label=Blaze&color=red" alt="Blaze"></a>
  <a href="https://hl7.org/fhir/R4"><img src="https://img.shields.io/badge/dynamic/json?url=https%3A%2F%2Fapi.konsulin.care%2Ffhir%2Fmetadata&query=%24.fhirVersion&label=FHIR&color=red" alt="Blaze"></a>
  <a href="https://github.com/konsulin-care/konsulin-api/wiki"><img src="https://img.shields.io/badge/read%20the%20docs-here-blue?style=flat" alt="Docs"></a>
  <a href="https://feedback.konsulin.care"><img src="https://img.shields.io/badge/discuss-here-0ABDC3?style=flat" alt="Static Badge"></a>
</p>

## Architecture

The backend aims for a **Clean Architecture** pattern with **API Gateway** design, serving as the entry point for all client applications (frontend, mobile apps, external integrators). Key architectural components:

- **API Gateway**: Central request router with authentication and authorization
- **FHIR Integration**: Blaze FHIR server for healthcare data storage (FHIR R4 compliant)
- **Authentication**: SuperTokens with magic link authentication
- **Authorization**: Role-based access control (RBAC) using Casbin
- **Session Management**: Redis-based session storage

## Features

- **Psychological Instruments**: Access to various psychometric tools and assessments
- **Digital Interventions**: Evidence-based exercises for self-compassion, mindfulness, and mental health
- **Appointment Management**: Schedule and manage appointments with psychologists
- **FHIR-Compliant Health Records**: Comprehensive health record management using FHIR R4 standards
- **Role-Based Access Control**: Fine-grained permissions system with multiple user roles

## Technology Stack

### Core Technologies
- **Language**: Go (version pinned in `go.mod`, installed by mise via the go.mod idiomatic version file)
- **HTTP Router**: Chi v5
- **Architecture**: Clean Architecture with API Gateway pattern
- **Toolchain**: [mise](https://mise.jdx.dev) for reproducible, version-pinned tooling (Go, golangci-lint, lefthook)

### Data Storage
- **Primary Data**: Blaze FHIR Server (FHIR R4 compliant)
- **Sessions & Cache**: Redis
- **Authentication Database**: PostgreSQL (SuperTokens only)

### Authentication & Authorization
- **Authentication**: SuperTokens (passwordless magic link)
- **Authorization**: Casbin RBAC
- **Session Management**: Redis-based sessions
- **API Keys**: Custom implementation for superadmin access

## Prerequisites

- [mise](https://mise.jdx.dev) — multi-language tool version manager
- Docker & Docker Compose
- Git

## Local Development Setup

### 1. Clone the Repository
```bash
git clone https://github.com/yourusername/be-konsulin.git
cd be-konsulin
```

### 2. Install Mise-Managed Tools
All tool versions are pinned in `mise.toml` for reproducible environments. Run:
```bash
mise install
```
This installs Go, golangci-lint, lefthook, hadolint, actionlint and yq at their pinned versions.

### 3. Git Hooks (lefthook)
Quality gates run automatically before every commit and push. `mise install` also
installs the hooks through mise's `postinstall` hook, so normally nothing else is
needed. To (re)install them by hand:
```bash
mise run hooks:install   # equivalent to `lefthook install`
```
`mise run setup` installs the hooks too.

**pre-commit** (fast, ~10s, no tests):
- **file hygiene**: trailing whitespace, end-of-file newline, large files, YAML parsing — fixes are re-staged automatically
- **golangci-lint**: gocognit and gocyclo (complexity <= 15), goconst (duplicate literals), dupl (code duplication), govet, staticcheck, errcheck — new code vs `HEAD` only
- **gofumpt**: strict Go formatting
- **go mod tidy**: prevents dependency drift
- **hadolint**: Dockerfile lint (only when a Dockerfile is staged)
- **actionlint**: workflow lint (only when a workflow is staged)

**pre-push** (comprehensive, in order):
- golangci-lint and gofumpt over the whole branch diff vs `origin/develop`
- `go test -race ./...`
- API scenario suite (`./test/api/...`, no Docker)
- govulncheck

Every gate is a mise task, so you can run them without committing:
```bash
mise run lint          # all linters over the whole repo
mise run lint:go --base origin/develop
mise run test
mise run test:api
mise run test:e2e        # live journeys on testcontainers (needs Docker)
mise run docs:openapi    # regenerate tmp/openapi.json from docs/api
mise run vuln
```

API testing is Go-only and has three tiers: unit tests, `test/api` scenarios
against the real router with in-process fakes, and `test/e2e` live journeys on
testcontainers. See [test/AGENTS.md](test/AGENTS.md) for the scenario catalog
and conventions. The HTTP contract lives in the contract-only OpenCollection
tree under [docs/api](docs/api); see [docs/api/AGENTS.md](docs/api/AGENTS.md).

> **GUI git clients:** hooks shell out to `mise`, so the client needs mise on
> its `PATH` (mise activated in the shell profile, or `mise activate --shims`).
> Without it the hooks fail with "lefthook: command not found". Bypassing the
> hooks with `git commit --no-verify` / `git push --no-verify` is not a way out —
> CI enforces the same gates.

### 4. Install Go Dependencies
```bash
go mod tidy
```

### 5. Configure Environment
Create a `.env` file in the root directory using `.env.example` as a template:
```bash
cp .env.example .env
```

`.env` is the **single source of truth**: it feeds both the API Gateway (loaded at startup via `godotenv`) and `docker compose` (via variable interpolation with sane fallbacks).

`.env.example` documents every variable in five sections:

1. **MINIMUM — copy & run** — the only values needed for local development. The Redis credentials are pre-filled to match `docker-compose.yml`; generate your own `APP_JWT_SECRET` and `SUPERADMIN_API_KEY`.
2. **REQUIRED IN NON-LOCAL** — enforced at boot by `validateNonDevConfig`/`validateNonDevDriverConfig`. Missing any of these outside `local`/`dev`/`test` environments stops the server.
3. **FUNCTIONALLY REQUIRED** — not boot-validated, but the webhook service and dashboard provisioning break without them.
4. **OPTIONAL** — commented out, each with its baked-in default; uncomment to override.
5. **GATEWAY / PARTY** — federation settings (`APP_GATEWAY_URL`, `APP_PARTY_*`); leave empty to run standalone. See [Federation](#federation).

`APP_ENV` in the MINIMUM section selects the environment. Set it to something other than `local`/`dev`/`development`/`test` and the Section 2 variables (plus the Redis credentials) become mandatory at startup.

**Ask fellow Engineers for .env credentials**

### 6. Start Development Services
Start the required services (PostgreSQL for SuperTokens, Redis, Blaze FHIR server, SuperTokens):
```bash
docker compose up -d
```

This will start:
- `postgres-core-konsulin`: PostgreSQL database for SuperTokens (port 7500)
- `redis-core-konsulin`: Redis for sessions and caching (port 6379)
- `blaze-core-konsulin`: Blaze FHIR server for healthcare data (port 8080)
- `supertokens-core-konsulin`: SuperTokens authentication service (port 3567)

### 7. Run the Backend Service
```bash
go run ./cmd/http
```

Mise tasks wrap these steps: `mise run setup`, `stack`, `dev`, `logs`, `verify`, `gateway`.

The API Gateway will be available at the configured port (default: check your `.env` file).

## API Architecture

### Request Flow
```
Client Request → API Gateway → Authentication → Authorization → Service Routing → Response
```

### Route Patterns
- `/auth/*` - Authentication and user management (SuperTokens)
- `/fhir/*` - FHIR resources (proxied to Blaze server with RBAC filtering)
- `/federation/*` - Federation gateway integration (see [Federation](#federation))
- `/hook/*` - Webhook handling (internal and external)

### Authentication & Authorization
The system uses SuperTokens for authentication with magic link login. Authorization is handled through Casbin RBAC with the following roles:

- **Guest**: Unauthenticated users with limited access
- **Patient**: Healthcare consumers
- **Practitioner**: Healthcare providers
- **Clinic Admin**: Healthcare facility administrators
- **Researcher**: Data analysts with access to anonymized datasets
- **Superadmin**: System administrators with full access

For detailed role permissions, see [`resources/rbac_policy.csv`](resources/rbac_policy.csv).

## Federation

The **Konsulin federation gateway** is a separate, Konsulin-hosted service that connects parties (hospitals, clinics, researchers). It is not the same thing as this backend's own "API gateway" role (auth, RBAC, routing in front of FHIR). This backend can act as a federation party.

### Standalone vs federation mode
- **Standalone**: `APP_GATEWAY_URL` is empty. The backend runs on its own and `/federation/*` routes answer `503 GATEWAY_NOT_CONFIGURED`. Magic links fall back to SuperTokens' built-in email sender, researcher invites cannot be delivered, Chatwoot sync and provider notifications are skipped, `/hook` and `/services` answer `503`, the pepper comes from `APP_PEPPER`, and referrals and research exports are unavailable.
- **Federation**: `APP_GATEWAY_URL` is set. `APP_PARTY_ID`, `APP_PARTY_PRIVATE_KEY` and `APP_PARTY_ENC_PRIVATE_KEY` are then required. A plain `http` gateway URL is accepted only when `APP_ENV` is `local`, `dev`, `development` or `test`.

### Routes
- `/federation/events`
- `/federation/deliveries/{listing}`
- `/federation/referrals`
- `/federation/research/exports` (and its download route, `/federation/research/exports/downloads/{token}`)

Inbound delivery from the gateway requires a public `https` URL for your backend.

For hosting independently, connecting to the federation (onboarding, keys, enrollment, deployment) and the federated listings table, see [docs/SELF-HOSTING.md](docs/SELF-HOSTING.md).

## Docker Deployment

### Build Vendor Dependencies
```bash
bash build-vendor.sh
```

### Build and Deploy
```bash
# Basic build
bash build.sh -a 'Your Name'

# Complete build with all parameters
bash build.sh -a 'Your Full Name' -e your.email@example.com -v develop
```

Parameters:
- `-a`: Author name
- `-e`: Author email
- `-v`: Deployment version (`develop`, `staging`, or `production`)

### Test Docker Build
```bash
# Comment out ENTRYPOINT in Dockerfile, then:
docker run --rm -it konsulin/api-service:0.0.1 bash
```

## API Documentation

The HTTP API contract is the contract-only OpenCollection tree in
[docs/api](docs/api). Each endpoint has one canonical request file with documented
inputs, examples and responses. Generate OpenAPI 3 from it with:

```bash
mise run docs:openapi   # writes tmp/openapi.json
```

See [docs/api/AGENTS.md](docs/api/AGENTS.md) for the file conventions and
[test/AGENTS.md](test/AGENTS.md) for how the API is tested.

## Health Checks

The service provides health check endpoints for monitoring:
- Redis connectivity
- FHIR server availability
- Service status

## Development Guidelines

### Code Structure
The project follows Clean Architecture principles:
- `cmd/`: Application entry points
- `internal/app/delivery/`: HTTP handlers and middleware
- `internal/app/services/`: Business logic and use cases
- `internal/app/contracts/`: Interface definitions
- `internal/app/drivers/`: External service drivers

### Key Middleware Chain
Request processing follows this middleware order:
1. Request ID generation
2. Structured logging
3. Body buffering
4. CORS handling
5. SuperTokens authentication
6. API key validation
7. Session management
8. Rate limiting
9. Error handling

### Rate Limiting and `APP_TRUSTED_PROXIES`

Rate limiting runs in memory (per process) via `httprate`. The key depends on the
request:

- authenticated sessions are keyed per user (`user:<uid>`)
- everything else is keyed per client IP (`httprate.CanonicalizeIP`, IPv6 masked to /64)
- the failed superadmin API-key budget is keyed per canonical client IP

Resolving the *real* client IP behind Traefik (Coolify) requires telling the
backend which peers may set `X-Forwarded-For`. That is `APP_TRUSTED_PROXIES`, a
comma-separated list of CIDRs or bare IPs (a bare IPv4 becomes `/32`, a bare
IPv6 becomes `/128`). Invalid entries stop the server at startup. Empty means no
trusted proxies: the client is the TCP peer (`RemoteAddr`) and all
`X-Forwarded-For` / `X-Real-IP` headers are ignored.

**Local development** — Traefik is not in front of the dev server:

```bash
APP_TRUSTED_PROXIES=127.0.0.1/32,::1/128
```

**Production (Coolify)** — trust the Docker network subnet(s) that Traefik and the
BFF live on. List them with:

```bash
docker network inspect coolify --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}'
```

Put the printed subnet(s) into `APP_TRUSTED_PROXIES`, including the IPv6 subnet if
the output has one. Cross-check against the `remote_addr` field in request logs
after deploy: it must be inside one of the trusted subnets, and `client_ip` must be
the actual visitor. If they disagree, the list is wrong.

Operational rules that keep client IPs meaningful:

- The BFF must call this API over its **internal Coolify service address**, not the
  public URL. Routing through the public URL sends the request back through
  Traefik, which **strips the BFF's `X-Forwarded-For`** and the API then sees the
  BFF as the client.
- **Do not publish the API port** (`ports:` in the service definition). A published
  port gives clients a path that bypasses Traefik entirely, so `RemoteAddr` is the
  only thing the API sees.
- If the Coolify network is **IPv4-only**, IPv6 visitors appear as the bridge
  gateway address rather than their own address. Trusting the shared subnet is a
  deliberate, accepted risk: any container on that subnet can pick its own
  rate-limit key. The alternative — not trusting the subnet — lumps every visitor
  behind Traefik into one bucket.
- Traefik's default configuration (no `forwardedHeaders.insecure` and no
  `forwardedHeaders.trustedIPs`) discards client-supplied `X-Forwarded-*` headers
  and appends only the socket IP, which is exactly what this model assumes.

## Contributing

We welcome contributions from team members. Please follow the established coding standards and architecture patterns.

## License

Konsulin is distributed under the [AGPL-3.0 License](./LICENSE). **You may not use Konsulin's logo for other projects.** Commercial licenses are available for organizations that wish to use this software without AGPL obligations. Contact [hello@konsulin.care](mailto:hello@konsulin.care) to obtain a commercial license.
