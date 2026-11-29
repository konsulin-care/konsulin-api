# Konsulin Backend — Agent's Guide

## Overview

Konsulin is a digital mental health platform API gateway. It routes requests to FHIR (Blaze), authentication (SuperTokens), and webhook services. The backend is a **stateless Go API gateway** — it owns auth, authorization (RBAC), and routing but no domain business logic.

## What This Project Achieves

- Passwordless magic-link authentication via SuperTokens
- Role-based access control (6 roles: Guest, Patient, Practitioner, Clinic Admin, Researcher, Superadmin)
- FHIR R4-compliant health record proxying (Blaze server) with role-based filtering
- Scheduled slot management with rolling window generation
- Async webhook forwarding with rate limiting and JWT-signed payloads

## Key Commands

```bash
mise run setup     # prepare .env and local prerequisites
mise run stack     # start dependencies (docker compose)
mise run dev       # run the HTTP server
mise run logs      # tail stack logs
mise run verify    # offline env checks (party verify)
mise run gateway   # gateway helper

# Tests
mise run test         # unit + API scenario suites
mise run test:api     # API scenario suites (no Docker)
mise run test:e2e     # live journeys on testcontainers (needs Docker)
mise run docs:openapi # regenerate OpenAPI from docs/api

# Build
bash build.sh -a 'Your Name'
```

`cmd/migration` is a library package (`Run(db)` applies SQL files from a `migration/` directory via sql-migrate) with no main and no caller yet. It is prepared for the next phase and is not runnable today.

## Modes

- **Standalone**: no `APP_GATEWAY_URL`; the backend runs on its own.
- **Federation**: `APP_GATEWAY_URL` set; the backend enrolls with the Konsulin-hosted gateway.

See [docs/SELF-HOSTING.md](docs/SELF-HOSTING.md).

## Quick Navigation

- **[cmd/AGENTS.md](cmd/AGENTS.md)** — Entry points: HTTP server, migration tool, example code
- **[internal/app/AGENTS.md](internal/app/AGENTS.md)** — Application layer: config, contracts, services, delivery, drivers
- **[internal/pkg/AGENTS.md](internal/pkg/AGENTS.md)** — Shared packages: FHIR client, DTOs, constants, utilities
- **[docs/AGENTS.md](docs/AGENTS.md)** — Documentation index: which doc answers what question
- **[test/AGENTS.md](test/AGENTS.md)** — Test tiers, scenario catalog, conventions and commands
- **[docs/api/AGENTS.md](docs/api/AGENTS.md)** — Contract-only OpenCollection source of truth for the HTTP API

## Reference Documents

- **[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)** — System architecture, request flow, tech stack, deployment
- **[docs/STANDARDS.md](docs/STANDARDS.md)** — Coding standards, Clean Architecture conventions, FHIR client rules
- **[docs/KNOWN-PITFALLS.md](docs/KNOWN-PITFALLS.md)** — Common mistakes, legacy debt, configuration gotchas
- **[docs/STRUCTURE.md](docs/STRUCTURE.md)** — Full directory tree with descriptions

## Tech at a Glance

| Layer | Technology |
|---|---|
| Language | Go (version in `go.mod`, mise follows it) |
| HTTP Router | Chi v5 |
| Auth | SuperTokens (magic link) + JWT |
| Authorization | Casbin RBAC |
| FHIR | Blaze server (FHIR R4) |
| Session/Cache | Redis |
| Logging | Zap (structured) |
| Configuration | Viper + godotenv |

## Architecture in One Sentence

Clients → API Gateway (auth → RBAC → routing) → Internal services (FHIR Blaze, webhooks)

## Important Conventions

- **Clean Architecture**: `delivery → services (core / fhir_spark / shared) → contracts → drivers`
- **All FHIR HTTP requests MUST use** `fhir_http_client.FHIRHTTPClient.Do()` — never raw `http.Client`
- **Middleware chain order**: RequestID → Logging → BodyBuffer → CORS → SuperTokens → APIKey → Session → RateLimit → ErrorHandler
- **RBAC model**: Casbin with `sub, method, path` matching; policies in `resources/rbac_policy.csv`
