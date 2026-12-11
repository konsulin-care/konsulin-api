# Known Pitfalls

Documented traps and gotchas. Update this file incrementally when discovering new issues.

## FHIR URL Double Slash

`config.FHIR.BaseUrl` has a trailing slash (`http://localhost:8080/fhir/`).

**Wrong**: `fmt.Sprintf("%s/%s/%s", baseUrl, resourceType, id)` → produces `http://localhost:8080/fhir//PractitionerRole/pr-123` (double slash)

**Correct**: `baseUrl + resourceType + "/" + id` → `http://localhost:8080/fhir/PractitionerRole/pr-123`

## Legacy Dependencies Not In Use

- **MongoDB driver** — included in `go.mod` but not actively used. The `models/` package has BSON tags from a past MongoDB era. Do not add new MongoDB code.
- **PostgreSQL references** — several outdated references in the codebase. The remaining PostgreSQL usage is ONLY for SuperTokens internal storage. Do not add new PostgreSQL queries.

## Rate Limiting Gaps

- Rate limiting uses `httprate`'s in-memory counter (per process). It is **not**
  backed by Redis and has **no distributed coordination**: each gateway instance
  enforces its own budget, so N instances allow up to N times the configured rate.
- Keys are real per-client keys, not the BFF/Traefik peer:
  - verified sessions: `user:<uid>` (set by `SessionOptional`)
  - everything else: `ip:` + `httprate.CanonicalizeIP(clientIP)` (IPv6 masked to /64)
  - failed superadmin API keys: canonical client IP, fixed budget of 10 failures
    per minute, blocked before the constant-time key comparison (so a blocked IP
    gets `429` + `Retry-After: 60` even with a valid key)
- The anonymous-session `guest_id` JWT is never used as a key.
- Client IP resolution depends on `APP_TRUSTED_PROXIES`: only peers inside a
  trusted prefix may supply `X-Forwarded-For`; the header is walked right-to-left
  and the first untrusted, parseable IP wins (an unparseable entry stops the walk
  and falls back to the peer). `X-Real-IP` is never read. Empty config = key on
  `RemoteAddr` only.
- Deployment caveats
  (see the README section on `APP_TRUSTED_PROXIES` for details):
  - The BFF must call the API via its **internal Coolify service address**. Going
    through the public URL makes Traefik strip the BFF's `X-Forwarded-For` and
    every request is attributed to the BFF.
  - **Do not publish the API port.** A published port bypasses Traefik, so the
    API sees the client socket directly and no headers are needed — but mixing
    both paths produces inconsistent keys.
  - If the Coolify network is **IPv4-only**, IPv6 visitors show up as the bridge
    gateway address, so they share a bucket.
  - Trusting the shared Coolify subnet lets **any container on that subnet choose
    its own rate-limit key**. This is an accepted risk; the proxy is inside the
    trust boundary.
  - Traefik's default (no `forwardedHeaders.insecure`, no
    `forwardedHeaders.trustedIPs`) strips client-supplied `X-Forwarded-*` and
    appends the socket IP. Do not enable `insecure`: it would let any visitor
    spoof its own client IP.

### Researcher endpoint limiter

The researcher lookup/invite routes reuse the same in-memory `httprate`
pattern: limits are **per process**, not shared across gateway instances, so N
instances allow up to N times the configured budget. The budgets are
`APP_RESEARCHER_LOOKUP_RATE_LIMIT` and `APP_RESEARCHER_INVITE_RATE_LIMIT`
(requests per fixed one-minute window). Also note that
`createPractitionerRoleIfNotExists` now matches by practitioner + code +
organization, so one researcher PractitionerRole is created per organization
and an existing role for a different organization is never reused.

## SuperTokens Configuration

- `SUPERTOKEN_API_KEY` must be ≥ 20 characters (SuperTokens enforces this server-side)
- Session expiry is configured by `login_session_expired_time_in_hours` — changing it does NOT invalidate existing sessions
- Magic link delivery uses the configured `mailer` service — if mailer is down, auth is broken

## Webhook Failure Policies

Webhook forwarding fails immediately and returns the error to the caller (`return_error`). There is no queue-based retry.

## Blaze 1.7.0 Tag And Filter Pitfalls

Verified against the local Blaze 1.7.0 image. These shape how ResearchStudy
collaborator tags and research databank queries may be written:

- **`_filter` is silently ignored** — a request carrying `_filter` returns every
  resource instead of the filtered set. Never rely on `_filter` for scoping;
  scope with explicit search params (or the gateway, post-response).
- **A PUT without `meta` drops all tags.** Blaze replaces the whole resource, so
  a body that omits `meta` (or `meta.tag`) erases the search-index tags.
  `$meta-add` / `$meta-delete` are **not supported** as a workaround, so any
  writer must resend the current tags. The gateway enforces this for
  ResearchStudy: a collaborator tag set that does not match the collaborator
  extensions is rejected with 422.
- **`_tag` search:** one param with comma-separated values is an OR, separate
  `_tag` params are an AND. `_tag=system|code` works as documented.
- **Referential integrity covers references, not tag codes.** A `sponsor`
  reference to a missing Organization is rejected, but a `meta.tag` code naming a
  missing id is accepted, so a stale tag is never caught by the server.

## Shared BFF Cache vs Identity-Filtered FHIR Responses

The sibling frontend BFF caches public-catalog GETs in `internal/proxycache` by
path + query only; it does not include the caller identity in the key.

- Before Practitioner projection, Guest requests skipped ownership filtering
  because `filterFHIRResponse` only filtered when `fhirID != ""`. An
  `_include=PractitionerRole:practitioner` therefore returned full Practitioner
  resources (telecom, address, birthDate, identifier) to anonymous callers.
- The shared BFF cache then served that guest-populated bundle to logged-in
  patients for the same URL, which is why patients saw practitioner names and
  private fields.
- The backend now projects every non-owner Practitioner on every GET,
  including Guest requests where the resolved `fhirID` is empty. Every cached
  variant is therefore reduced to the public field set; owner, Clinic Admin and
  Superadmin responses still carry full fields.
- Remaining caveat: the BFF can serve a reduced cache entry to an owner for a
  cacheable public-catalog URL. The backend itself returns full fields to that
  owner, and a direct `GET /fhir/Practitioner/<id>` is not cacheable. The
  companion BFF change is to cache anonymous requests only, or to add an
  identity dimension to the cache key.

## Casbin Policy CSV Ordering

Casbin evaluates policies in file order. If a deny rule exists but appears after an allow rule, the allow rule wins. Always order policies so that more specific rules come before general ones.

## Slot Generation (removed)

Backend free-slot generation (cron worker, on-demand regeneration hook, and the `SLOT_WINDOW_DAYS` / `SLOT_WORKER_CRON_SPEC` config) was removed. Free slots are now transient resources created by the BFF service right before a booking, and the frontend infers availability from `PractitionerRole.availableTime` minus non-free slots (`busy`, `busy-unavailable`, `busy-tentative`). The backend only stores non-free slots; a booking's free slot is flipped to `busy-tentative`/`busy-unavailable` on payment.
