# CI/CD Pipelines

Deployment and PR gating are fully automated via GitHub Actions.

## Flow

```
push to develop/main
      │
      ▼
main.yml ──► docker-build.yml ──► trigger-coolify.yml ──► deploy.yml
 (orchestrator)  (build & push image)   (Coolify webhook)   (SSH status check)

pull request to develop/main
      │
      ▼
pr.yml ──► quality / static-security / codeql / integration / e2e / build
 (authoritative PR gate; all jobs are required checks)

weekly (cron Mon 03:00 UTC)
      │
      ▼
security-weekly.yml ──► zap-api-scan + fuzz jobs
```

## Workflows

### PR gate — `pr.yml` (authoritative, cannot be bypassed with `--no-verify`)

Every pull request to `develop`/`main` runs six independent jobs. **All six
are configured as required status checks** in branch protection for
`develop`/`main`, so a PR cannot merge unless every gate is green.

### Fork pull requests

The `integration` job needs repository variables (`vars.*`) for the disposable
environment, and GitHub does **not** expose repository variables to workflows
triggered by `pull_request` events from forks. The job therefore **skips
itself on fork PRs** (`github.event.pull_request.head.repo.full_name ==
github.repository`):

- Same-repo PRs (feature branches pushed to `konsulin-care/konsulin-api`): the
  full environment + ZAP baseline runs with the repository variables resolved.
- Fork PRs (external contributors): the job shows as skipped instead of
  failing on missing variables. The check still runs for those commits after
  merge, on `develop`, where the variables are available.

Keep secret-using jobs behind this guard; never switch them to
`pull_request_target` to "fix" fork coverage — that runs base-branch workflow
code with fork-influenced inputs and is a known secret-leak vector.

| Job | Checks |
|---|---|
| `quality` | gofumpt (changed files), `go mod tidy`, golangci-lint (new issues vs base), `go vet`, `mise run test` (`test:unit` + `test:api`, both `-race`) |
| `static-security` | govulncheck (blocking), Trivy vuln scan (blocking, HIGH/CRITICAL), Trivy secrets/config (SARIF, non-blocking) |
| `codeql` | CodeQL Go analysis (SARIF into Code Scanning) |
| `integration` | disposable Docker env (`ci-env` action) + OWASP ZAP baseline scan against `http://app:3200` (`-I`: warnings non-blocking). Report uploaded as an artifact. |
| `e2e` | live journeys in `test/e2e` on testcontainers (`mise run test:e2e`); Docker is provided by the ubuntu runner |
| `build` | vendor + app image build, then a blocking Trivy **image** scan (OS-level CVEs) with SARIF |

### Weekly security — `security-weekly.yml` (scheduled, non-blocking for PRs)

Runs Mondays 03:00 UTC on the default branch (also `workflow_dispatch`):

- **`zap-api-scan` job**: disposable env → OWASP ZAP active API scan
  against the generated OpenAPI document (report JSON/HTML published as the
  `zap-api-scan` artifact only, not uploaded as SARIF) → govulncheck + Trivy
  freshness scans. The weekly Trivy SARIF upload uses the explicit category
  `trivy-fs`, shared with the PR `static-security` scan, so Code Scanning can
  diff PR and base-branch configurations (the PR image scan uses
  `trivy-image`). ZAP *complements* the Go API scenario tests; it never
  replaces them.
- **`fuzz` job**: coverage-guided Go fuzzing over the service-layer parse
  entry points (FHIR bundle/invoice responses, Xendit callbacks, webhook
  bodies), 2m budget per package. A crasher fails the run — triage the saved
  `testdata/fuzz` corpus and fix the bug.

Active DAST and fuzzing stay off the blocking PR path: the PR gate must remain
fast and deterministic.

### Deployment — `main.yml`, `docker-build.yml`, `trigger-coolify.yml`, `deploy.yml`

- `main.yml` — orchestrator on push to `develop`/`main`: builds, deploys to
  dev (`develop`) or prod (`main`), then verifies the container is running.
- `docker-build.yml` — reusable build: vendor image, then app image (dev:
  `nightly`/`dev-$SHA`; prod: `latest`/git tag), pushes to Docker Hub.
- `trigger-coolify.yml` — reusable deploy trigger (Coolify restart webhook).
- `deploy.yml` — reusable SSH container status check.

## Required repository secrets

| Secret | Used by | Scope |
|---|---|---|
| `DOCKER_USERNAME`, `DOCKER_PASSWORD` | `docker-build.yml` | repo |
| `COOLIFY_URL`, `COOLIFY_SERVICE_DEV`, `COOLIFY_SERVICE_PROD`, `COOLIFY_TOKEN` | `main.yml` → `trigger-coolify.yml` | repo |
| `SSH_HOST`, `SSH_USERNAME`, `SSH_KEY` | `main.yml` → `deploy.yml` | repo |
| `XENDIT_SANDBOX_API_KEY` | removed from the PR path; still used by the weekly workflow until it is migrated | repo |
| `CI_POSTGRES_PASSWORD` | `ci-env` action → `.env.ci` (postgres + SuperTokens URI) | env `Pull Request Screening` |
| `CI_REDIS_PASSWORD` | `ci-env` action → `.env.ci` (redis) | env `Pull Request Screening` |
| `CI_SUPERTOKEN_API_KEY` | `ci-env` action → `.env.ci` (SuperTokens core + SDK) | env `Pull Request Screening` |
| `CI_SUPERADMIN_API_KEY` | `ci-env` action → `.env.ci` + health smoke test | env `Pull Request Screening` |
| `CI_JWT_HOOK_KEY` | `ci-env` action → job env (webhook JWT signing) | env `Pull Request Screening` |

Environment secrets live under **Settings → Environments → "Pull Request
Screening"**; only jobs that declare `environment: "Pull Request Screening"`
(currently the weekly `zap-api-scan` job) can read them. The PR
`integration` job consumes repository *variables* (`vars.*`) and therefore
skips itself on fork PRs.

## Tooling decisions and boundaries

- **Semgrep runs via the GitHub App, not CI.** The Semgrep GitHub App posts
  findings on every open PR through its own check run, so a CI step would be
  redundant. Configured app behavior lives in the Semgrep dashboard.
- **DeepSource is retained deliberately.** It previously found issues that
  DeepScan, Codacy, and SonarCloud all missed; this demonstrated value is the
  topic-level exception to tool consolidation (config: `.deepsource.toml`).
  Revisit only if it starts producing duplicate/low-value findings.
- **CodeRabbit** remains the PR review assistant (`.coderabbit.yaml`), not a
  blocking gate.
- **ZAP runs as uid 1000 inside the container.** The `zaproxy/zaproxy` image's
  `zap` user owns `/home/zap` and `/zap`, so the scan steps pass
  `--user "1000:$(id -g)"` and keep the report dir group-writable
  (`chmod 775 zap`). Never grant world-writable permissions: SonarCloud flags
  them as `githubactions:S2612` and the quality gate fails the security rating.

### Pinning policy

Security-relevant tool versions are pinned, not floating:

| Tool | Pin | Kept fresh by |
|---|---|---|
| `gofumpt` | `v0.11.0` | Renovate (gomod `tool` directive; grouped with the mise `gofumpt` pin) |
| `govulncheck` | `v1.7.0` | Renovate (gomod `tool` directive) |
| `trivy-action` | commit SHA `ed142fd…` `# v0.36.0` | Renovate (github-actions) |
| `mise-action` | commit SHA `c37c932…` `# v2` | Renovate (github-actions) |
| `ssh-action` | commit SHA `0ff4204d…` `# v1.2.5` | Renovate (github-actions) |
| Trivy binary version | `v0.74.0` (action input) | Renovate (regex manager via the `# renovate:` annotation above each `version:` input) |
| `actionlint` (mise, lefthook hook) | `v1.7.12` | Renovate (mise manager) |
| ZAP image | `ghcr.io/zaproxy/zaproxy:2.17.1` | Renovate (regex manager) |

**SHA + tag comment pattern.** `trivy-action` is pinned to a full commit SHA
with a `# v0.36.0` comment because the March 2026 supply-chain incident
published a malicious Trivy `v0.69.4` release and re-tagged action refs. The
SHA makes the pin immutable; the tag comment lets Renovate bump it to the
next release. Follow this pattern for any action that pulls a binary or image.

**Renovate boundaries.** `renovate.json` at the repo root configures Renovate
(the Mend GitHub App), extending `config:best-practices`. Version sources of
truth: the Go version lives only in the `go.mod` `go` directive and mise
follows it (`idiomatic_version_file_enable_tools` in `mise.toml`); every other
tool version lives in `mise.toml`. Workflows install tools from both via
`.github/actions/setup-tools`, so no Go version is duplicated in any workflow.
Renovate bumps the `go` directive together with the Docker `golang` images
(one `go toolchain` group); Docker base images are grouped with their
`mise.toml` counterparts the same way. Indirect
`go.mod` deps are not updated (they move with direct deps via `go mod tidy`),
and `:latest` compose images are out of scope. `gateway-sdk-go` upgrades are
deliberate, separate PRs — never grouped, never automerge — checked against
the SDK's `COMPATIBILITY.md` first (PROPOSAL BK-FED-007). Image tags inside
`docker run` inputs are tracked by a Renovate regex manager instead of being
bumped manually.

## Validation strategy

- `actionlint` runs in the lefthook `pre-commit` hook (`mise run lint:actions`)
  and validates every workflow on each commit.
- `act` is a manual smoke test for workflow edits — **not** wired into hooks,
  because it cannot fully emulate GitHub and would gate pushes on false
  negatives.
- The authoritative check is the PR itself: for `pull_request` events GitHub
  executes the head-branch version of the workflow.
