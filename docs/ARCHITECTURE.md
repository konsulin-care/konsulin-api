# Architecture

## System Overview

Clients → **API Gateway** (auth → RBAC → routing) → Internal (Blaze FHIR, webhooks). Payments are handled by the federation gateway.

## High-Level Architecture

```
Request → RequestID → Logging → BodyBuffer → CORS
  → SuperTokens (auth) → APIKey (superadmin)
  → Session → RateLimit → ErrorHandler → Router
```

Routes:
- `/api/v1/*` — Business API (auth, payments, schedules, webhooks)
- `/fhir/*` — FHIR proxy to Blaze server with RBAC filtering
- `/api/v1/tx` — Terminology proxy

## Clean Architecture Layers

| Layer | Directory | Responsibility |
|---|---|---|
| Delivery | `internal/app/delivery/http/` | HTTP handlers, controllers, middleware |
| Services | `internal/app/services/` | Business logic (core/fhir_spark/shared) |
| Contracts | `internal/app/contracts/` | Interface definitions |
| Drivers | `internal/app/drivers/` | Infrastructure wrappers (Redis, logger) |
| Config | `internal/app/config/` | Environment + YAML config loading |

## Request Flow

### FHIR Proxy Flow
```
/fhir/* → Auth Middleware → RBAC Filter → Proxy Bridge → Blaze Server → Response Filter
```

### Payment Flow
```
/pay/* → Auth Middleware → RBAC Filter → Federation Gateway (payments handled by the gateway)
```

### Auth Flow
```
/auth/* → SuperTokens Middleware → Session Validation → RBAC Check → Response
```

## Authorization (RBAC)

6 roles: Guest, Patient, Practitioner, Clinic Admin, Researcher, Superadmin

Casbin policy model: `sub, method, path` matching with role inheritance.
Policies in [`resources/rbac_policy.csv`](../resources/rbac_policy.csv).
Model in [`resources/rbac_model.conf`](../resources/rbac_model.conf).

Clinic Admin and Researcher are practitioners with a specialized
PractitionerRole coding (`Administrative healthcare staff` = SNOMED 224608005,
`researcher` = HL7 practitioner-role). Sessions holding those roles resolve to
their Practitioner FHIR identity; the ownership engine's code-conditioned rules
do the role gating, so Casbin subjects stay untouched.

## Ownership Model

Ownership is enforced by a single declarative spec in
[`internal/pkg/ownership`](../internal/pkg/ownership): one `ResourceRule` per
FHIR resource type is the single source of truth for read ownership, write
body validation, and search-query scoping. It replaced the legacy
`RequiresPatientOwnership` / `RequiresPractitionerOwnership` / `IsPublicResource`
maps and the scattered per-type switches in the auth/proxy middlewares.

### Scopes

| Scope | Meaning |
|---|---|
| `Public` | Readable by any caller without ownership proof (catalog/system resources) |
| `Directory` | Readable by any caller, but non-owners see only `PublicFields`; `Refs` and `CodeAllow` prove full-field access |
| `Patient` | Owned by a patient identity via its reference elements |
| `Practitioner` | Owned by a practitioner identity via its references |
| `Person` | Owned by a Person identity (no session resolves to Person yet; reads fail closed) |
| `Shared` | Owned by any identity its refs name (Communication sender/recipient, Encounter subject/participant) |
| `Internal` | Gateway-only; denied on the FHIR proxy |

### Rules

Each rule declares:

- `Refs` — gjson paths (e.g. `subject.reference`, `participant.#.actor.reference`)
  that confer ownership when they reference an owned Patient / Practitioner /
  PractitionerRole / Person id.
- `WriteRefs` — body references a write must carry (strict on PUT, lenient on
  POST); `WriteBypassCodes` exempt code holders (e.g. clinic admin managing
  PractitionerRole for others).
- `SearchParams` / `SearchAllowances` — query params that scope entry-level
  searches; code-conditioned allowances implement researcher scoped reads
  (Communication by topic/sender/recipient, QuestionnaireResponse by identifier).
- `PractitionerRoleCodings` — restrict the whole rule to callers holding a
  coding; `CodeAllow` permits non-owner reads (researcher Communications,
  clinic-admin Practitioner directory) subject to `RedactKeep` field reduction.
- `PublicFields` — for a `Directory` rule, the fields a non-owner keeps.
  `HoldsFullRead` uses `Refs` and `CodeAllow` to decide who sees full fields.
- `WriteCheckerName` — named I/O write strategies (schedule, invoice, slot,
  questionnaire_response) preserved from the legacy per-type logic.
- `Checker` — read-path strategies (invoice public-if-whitelisted-actors).

### Behavior

- **Fail-closed flip**: resource types with no rule deny at runtime. A
  completeness test fails on any type reachable via `rbac_policy.csv` without a
  rule.
- **Reads** are filtered post-response (bundle entries, single resources,
  Communication redaction, Practitioner field projection); GET requests bypass
  pre-request ownership checks.
- **Writes** (POST/PUT bodies) are validated pre-request against `WriteRefs`,
  plus named body-only checkers. The write-validation matrix:

  | Method | WriteRefs | Named write checkers |
  |---|---|---|
  | POST | lenient (missing ref tolerated) | body-only: `slot` (patient must set busy/busy-unavailable), `invoice` (participant actor must reference the caller's own practitioner or a PractitionerRole) |
  | PUT | strict (every ref present and owned) | all named checkers (`schedule`, `slot`, `invoice`, `questionnaire_response`) |
  | DELETE/PATCH | n/a | `ValidWriteQuery` (below) |

  `schedule` and `questionnaire_response` are PUT-only by design: they verify
  the canonical stored resource by id, which a create cannot satisfy.
- **ResearchStudy writes carry their own gate** (see
  [ResearchStudy parties](#researchstudy-parties) below). ResearchStudy stays a
  public-scope rule with no `WriteRefs`; instead `checkResearchStudyWrite` runs
  in `checkSingle` (so transaction-bundle entries are covered) after the
  public-GET bypass and before Casbin dispatch, and rejects with 403 or 422.
- **Mutating queries** (DELETE/PATCH) are gated by `ValidWriteQuery`, which
  fails closed: identity resources (Patient/Practitioner) require an owned path
  id or `_id`; QR/Communication require an anchored identity scope (patient
  own-ref, allowance-anchored param, or identifier — no practitioner
  exemption); scoped and public types require an ownership SearchParam present
  with every value owned. A completeness test asserts every DELETE/PATCH policy
  row for a FHIR identity role targets a scoping-capable type (identity or ≥1
  SearchParam), so a future unvalidated mutating row fails CI.
- **Practitioner relationship seeding** runs only for sessions that genuinely
  hold the Practitioner role (`HoldsPractitionerRole`). Researcher and Clinic
  Admin sessions resolve as practitioners and keep their role codings, but
  never inherit relationship-based patient identities. A practitioner's own
  dual-identity Patient record is seeded by the SuperTokens identifier
  (`https://login.konsulin.care/userid|uid`), never by shared email, so legacy
  or directly-created records with colliding emails are irrelevant.
  Consequence: patient-scoped reads for a genuine practitioner match their own
  record and self-referenced resources; viewing other patients' records must
  come from an explicit relationship mechanism, not an email heuristic.
- **PractitionerRole is a public directory** by design: by-id, listing, and
  search reads are fully public (patients look up which practitioner holds a
  role at a clinic). The rule's SearchParams scoping is latent — it is
  exercised only on the mutating path, which the policy does not grant.
- **Practitioner is a public directory with a field-reduced representation**:
  every role may read any Practitioner by id and via a
  `_include=PractitionerRole:practitioner`. Non-owners receive only
  `resourceType`, `id`, `meta`, `name`, `photo`, `gender`, `qualification` and
  `communication`; the owner, Clinic Admin and Superadmin receive every field.
  Projection runs for every GET, including Guest requests with no resolved
  FHIR identity (`fhirID == ""`), because that path previously returned the
  full included resource. Directory GETs bypass the per-resource Casbin row
  the same way public reads do, so **no `rbac_policy.csv` change is needed**;
  writes still use the existing rows and `WriteRefs`.
- **Communication `subject.reference` grants the subject patient read
  ownership**: a referral or clinical note about a patient is readable by that
  patient even when they are neither sender nor recipient. Intended; writes
  still require `sender`.
- **POST Patient with an explicit `id` is denied for non-owners** (the `id`
  WriteRef, consistent with the referral-id forgery guard). Onboarding uses
  server-assigned ids, so no flow breakage.
- **Referenced-bundle-keep is strict and practitioner-only**: bundle entries
  referenced by a caller-owned resource survive only when `OwnedBy` confirms
  the caller owns them (fail-closed — unknown/internal types drop).
  Public-scope includes (PractitionerRole, Location, Organization) always
  survive; a co-worker's scoped Patient resource referenced by an owned
  Appointment is dropped. A co-worker's Practitioner survives as a directory
  read and is projected to the public fields. Ref collection runs only for
  genuine Practitioner sessions (`HoldsPractitionerRole`), never for Researcher
  or Clinic Admin.
- **Conformance**: a test asserts every Patient/Practitioner ref exists in the
  vendored FHIR R4 CompartmentDefinitions
  (`resources/fhir/CompartmentDefinition-{patient,practitioner}.json`), with a
  documented `nonCompartmentRefs` allowlist for the few exceptions.

### ResearchStudy parties

A ResearchStudy records its parties differently from FHIR R4's flat references:

- `principalInvestigator` references a `PractitionerRole/<id>` whose coding is
  `http://terminology.hl7.org/CodeSystem/practitioner-role|researcher`. Legacy
  studies may still reference `Practitioner/<id>`.
- `sponsor` references an `Organization/<id>`.
- `contact[]` carries the ContactDetail name and email. Informational only, no
  rules.
- Collaborators live in the root extension
  `http://hl7.org/fhir/5.0/StructureDefinition/extension-ResearchStudy.associatedParty`
  (sub-extensions `role` = `http://hl7.org/fhir/research-study-party-role|collaborator`
  and `party` = `Organization/<id>` or `PractitionerRole/<id>`). The extension is
  the source of truth.
- `meta.tag` mirrors the collaborators so Blaze can index them, with the bare id
  as the tag code:
  `http://konsulin.care/fhir/CodeSystem/research-collaborator-organization|<org id>`
  and
  `http://konsulin.care/fhir/CodeSystem/research-collaborator-practitioner-role|<role id>`.

Write rules (enforced by `checkResearchStudyWrite` → `checkResearchStudyPost` /
`checkResearchStudyPut` in the middlewares):

- **Create (POST, Researcher):** `principalInvestigator` must reference one of
  the caller's *active* researcher PractitionerRoles (active, and coded
  researcher). A missing, `Practitioner/`, foreign, inactive, or non-researcher
  role is rejected with **403** — the shape checks run before any FHIR lookup,
  so a body-less request never reaches Blaze.
- **Update (PUT, Researcher):** the path id is mandatory (conditional/collection
  PUTs are rejected before any lookup). The stored study is loaded with an `_id`
  search and its `principalInvestigator` must be one of the caller's researcher
  PractitionerRoles or, for legacy studies, the caller's own `Practitioner/<id>`.
  The body must keep that `principalInvestigator` unchanged: **PI transfer is out
  of scope**, and a legacy `Practitioner` PI is deliberately *not* upgraded to a
  role (pre-release data is ephemeral). Failures are **403**; a lookup error
  fails closed. A PUT to an unknown id is treated as a create, because Blaze
  upserts.
- **Collaborator index (all non-superadmin POST/PUT):** the set of collaborator
  tags must exactly equal the set of collaborator `party` references in the
  extensions. A mismatch — a dropped `meta`, a stale tag, or a party that is not
  an Organization or PractitionerRole — is rejected with **422**. Both statuses
  use the standard error envelope (`{status_code, success, message, ...}`), not a
  raw OperationOutcome, and the mapping also applies to transaction-bundle
  entries (`authErrorResponse`).
- **Superadmin bypasses** all of the above.
- **Reads are unchanged:** ResearchStudy keeps its public scope; no Casbin rule
  changed.

Researcher role resolution (`resolveResearcherRoles`) fills
`OwnershipContext.ResearcherRoles` (PractitionerRole id → Organization id). That
field is deliberately separate from `PractitionerRoleIDs`: researcher roles gate
ResearchStudy writes and the databank export, and must never widen general
PractitionerRole read ownership. It is populated on the write path only, not in
`buildOwnershipContext`, so ordinary researcher reads pay no extra lookup.

**Deviation from `PROPOSAL.md`.** BK-FHIR-002 says the research party work
preserves Researcher behaviour inside the ownership rules. This is a deliberate
and documented exception: the previous public-scope ResearchStudy rule let any
Researcher write any study. The rules above tighten it to the principal
investigator, which the frontend design session agreed to.

**Data access (research databank export, not implemented yet).** The export must
scope the derived store by these rules:

- Full access when the caller is the principal investigator (via one of their
  PractitionerRoles or the legacy Practitioner reference), a collaborating
  PractitionerRole, or a PractitionerRole whose `organization` is the sponsor.
- Partial access when the caller's organization is a collaborating organization:
  only participants tagged
  `http://konsulin.care/fhir/CodeSystem/research-recruited-by-organization|<that org>`.
- A researcher holding several PractitionerRoles gets the union of what each role
  allows.

Design: the extractor reads `research-recruited-by-organization` from each
ResearchSubject and stores it as a `recruited_by_org` column on every derived row
for that subject; the requesting backend computes the caller's access from its
own Blaze data and embeds it in the export ticket scope; the exporter filters
rows by it. Two current limits: QuestionnaireResponse is not extracted at all
yet (so the "every research QuestionnaireResponse" tag has nothing to scope), and
the export endpoints are not wired in `cmd/http/research.go`.

Known limitations, consciously accepted:

- A patient writes their own ResearchSubject and QuestionnaireResponses, so a
  forged `research-recruited-by-organization` tag is possible. Validating it
  against the study's collaborator list is out of scope for now.
- Blaze enforces referential integrity for `sponsor` but that is unconfirmed for
  references *inside* extensions, so a collaborator `party` may point at a
  resource that does not exist. Nothing reads collaborator parties to authorize
  access today, and the databank design re-reads them server-side.

### Researcher invites and affiliations

Three Researcher-only endpoints let the research study form add collaborating
researchers and study-party organizations. All return raw JSON (no
`{success,message,data}` envelope); errors use the standard error envelope.

- `GET /api/v1/research/researchers?email=<email>` looks up an exact,
  case-insensitive, trimmed email. It returns
  `{status, practitionerId?, name?, affiliations[]}` where `status` is one of:
  - `researcher` — an account and/or Practitioner exists with at least one
    active researcher PractitionerRole.
  - `not_researcher` — an account or Practitioner exists but no active
    researcher role (`practitionerId`/`name` present only when a Practitioner
    exists).
  - `not_found` — no account and no Practitioner.

  Affiliations list `{practitionerRoleId, organizationId, organizationName}`.
  The response never carries email, telecom or SuperTokens ids.
- `POST /api/v1/research/researchers` is an idempotent register-or-invite. It
  resolves organizations (`{id}`, `{rorId, name}` or `{name}`), then
  get-or-creates the SuperTokens account, adds the Researcher role only when it
  is absent while keeping existing roles, resolves or creates the Practitioner,
  and creates one active researcher PractitionerRole per resolved organization.
  An empty organization list uses `Organization/archetype`
  (`constvars.KonsulinOrganizationResourceID`) and never creates it; its name is
  the `APP_ORGANIZATION_NAME` default. All organizations are validated and
  resolved before any SuperTokens or FHIR write, so an unknown organization is
  a 422 with nothing half-created. A magic-link invite (redirect `/research`)
  is sent only when the account was created or gained the Researcher role; an
  existing researcher that only gains an affiliation gets no email, and an
  unavailable sender is reported as `invited=false` with HTTP 200.
- `POST /api/v1/research/organizations` stores the study-party organizations a
  study write will reference. It accepts up to 20 client-keyed entries and
  builds every FHIR Organization body server-side from the allow-listed fields
  (`active`, `name`, `alias`, `identifier`, `address{city,country}`, work
  `telecom`). A `rorId` entry is deduplicated by
  `identifier=https://ror.org|<rorId>` and upserted under the deterministic id
  `Organization/ror-<rorId>` via Blaze update-as-create, so independent callers
  converge on the same resource; an entry without a `rorId` is always created
  with a fresh server-assigned id. The raw answer is
  `{"resolved":{"<key>":"<organizationId>"}}`.

The routes are gated by a per-caller (uid, IP fallback) httprate limiter with
independent fixed one-minute windows: `APP_RESEARCHER_LOOKUP_RATE_LIMIT`
(default 30) for the lookup and `APP_RESEARCHER_INVITE_RATE_LIMIT` (default 10)
for both the invite and organization-create writes. Like the global limiter, it
is in-memory and therefore per process. Part C (overwriting
`ResearchStudy.contact` with the PI email) is deferred.

### Adding a new resource type

1. Add one `ResourceRule` entry in `internal/pkg/ownership/rules.go` (derive
   reference paths from the FHIR compartment; see the conformance test).
2. Add the policy row(s) in `resources/rbac_policy.csv`.
3. If the write path needs I/O or legacy quirks, name a `WriteCheckerName` and
   implement it in the middleware's `validateResourceOwnership` dispatch.
4. Add table-driven tests (read/write/search fixtures) in the ownership package
   and run `go test ./...`.

## Tech Stack

| Category | Technology |
|---|---|
| Language | Go (version in `go.mod`, mise follows it) |
| Gateway SDK | `github.com/konsulin-care/gateway-sdk-go` (pinned) — sole importer: `internal/app/drivers/gateway` |
| HTTP Router | Chi v5 |
| Auth | SuperTokens (passwordless magic link) |
| Authorization | Casbin v2 |
| FHIR | Blaze (FHIR R4), proxied internally |
| Session/Cache | Redis |
| Logging | Zap (structured) |
| Config | godotenv (.env) |
| Container | Docker multi-stage (Alpine) |
| Deployment | Coolify (deploy triggered by .github/workflows) |

## Key Dependencies

- `github.com/go-chi/chi/v5` — HTTP router
- `github.com/supertokens/supertokens-golang` — Auth
- `github.com/casbin/casbin/v2` — RBAC
- `go.uber.org/zap` — Logging
- `github.com/joho/godotenv` — Config (.env loading)
- `github.com/konsulin-care/gateway-sdk-go` — gateway client, imported only by the SDK adapter `internal/app/drivers/gateway`

## Deployment

- **Domain**: api.konsulin.care
- **SSL**: Let's Encrypt (via Nginx reverse proxy)
- **Infra**: Docker Compose services (Redis, Blaze, SuperTokens, PostgreSQL)
- **CI/CD**: GitHub Actions (`.github/workflows/`) → Coolify
