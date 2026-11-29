# docs/api/ — API Contract Conventions

`docs/api/` is the **contract-only** source of truth for the Konsulin HTTP
API. It describes the endpoints, their inputs and their documented responses
as OpenCollection YAML. It is not a test runner: the collection carries no
scripts, assertions, setup, cleanup, chaining or runtime state.

Behaviour is tested elsewhere:

- `test/api/` — scenario tests for the real router, middleware chain and RBAC
  policy, with in-process fakes for external services.
- `test/e2e/` — live journeys against the built binary and containerised
  dependencies.
- `mise run docs:openapi` — generates the OpenAPI document from this tree.

## Rules

1. **Contract only.** A request file documents an endpoint; it never prepares
   state, stores values between requests or asserts on a live response.
2. **One canonical request per endpoint.** Each method and path pair has
   exactly one request file. Do not add per-scenario copies of the same
   endpoint.
3. **Variants are examples.** Alternative inputs, success cases and error
   cases belong in the request's `examples` block, not in extra request files.
4. **Inputs are placeholders.** Caller-supplied values are written as
   `{{var}}` and documented under `### Inputs`. Environment configuration is
   read from `{{process.env.NAME}}`. Values are never captured or persisted.
5. **Scenarios live in Go.** Test setup, fakes and assertions belong in
   `test/api/` or `test/e2e/`, never in this directory.

## Layout

| Path | Purpose |
|---|---|
| `opencollection.yml` | Collection manifest: name, proxy config and shared headers. Declares no runtime variables. |
| `<area>/folder.yml` | Folder metadata and docs for a group of endpoints. Contains no scripts. |
| `<area>/<endpoint>.yml` | One canonical request per endpoint. |

## Request file shape

A request file contains:

- `info` — name, `type: http`, `seq`, and tags.
- `http` — method, URL, headers, query parameters and JSON/FHIR body.
- `settings` — request encoding, timeout and redirect behaviour.
- `examples` — documented request/response pairs for variants and errors.
- `docs` — markdown description with `### Inputs`, request fields, and
  `### Responses`.

The URL always starts with `{{process.env.APP_BASE_URL}}`, for example:

```yaml
url: "{{process.env.APP_BASE_URL}}/fhir/Patient?identifier=https://login.konsulin.care/userid|{{userId}}"
```

## FHIR proxy requests

Requests under `fhir/` are proxied to the Blaze FHIR server. The gateway
forwards the method, path, query and body unchanged and filters the response
by the caller's RBAC policies. See `fhir/folder.yml` for the shared FHIR
headers and request shape.

## Generated OpenAPI

`internal/pkg/apidocs` parses this tree, and `cmd/openapi` converts it into an
OpenAPI 3 document:

```bash
mise run docs:openapi   # writes tmp/openapi.json
```

A drift guard fails when the generated document and the documented requests
disagree, so this directory is the only place to change the API contract.

## Related Files

- `internal/pkg/apidocs/` — OpenCollection parser and OpenAPI generator
- `cmd/openapi/` — generator entry point
- `test/api/`, `test/e2e/` — scenario and live API tests
- `docs/AGENTS.md` — documentation index
