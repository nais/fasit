# Unified Fasit API (`/api/v1`) with Zitadel and GitHub OIDC authentication

We will introduce a unified JSON API at `/api/v1` on a dedicated ingress host (`fasit-api.nais.io`, starting on `internal-haproxy`), replacing the ad-hoc `/github/deployment` endpoint over time and dropping the legacy "deployment" terminology in favor of **assignments** (matching `CONTEXT.md`). The API authenticates both nais.io operators (via Zitadel JWT access tokens from `auth.nais.io`) and GitHub Actions workflows (via GitHub OIDC tokens from `token.actions.githubusercontent.com`), with explicit per-route authorization per issuer. The browser UI on `fasit.nais.io` stays behind Google IAP unchanged.

## Context

- `fasit.nais.io` sits on the shared `external-iap-haproxy` backend (also Atlantis, monitoring, m8e, billing view). Fasit only validates the IAP assertion and reads the user's email; there are no roles.
- IAP programmatic access for user accounts requires a custom desktop OAuth client allowlisted on the backend, distributing its client secret to CLI users, and per-hour token refreshes. IAP's OAuth Admin API is shut down, so the setup is manual. Service-account access through IAP loses the human identity that the audit log relies on.
- Today Fasit has two separate programmatic endpoints on `fasit-deploy.nais.io` (`internal-haproxy`): `POST/GET /github/deployment` (GitHub OIDC) and `GET /api/tenants` (unauthenticated). There is no API a CLI such as `narc` (or a future standalone Fasit CLI) can use to inspect environments, features, and assignments.
- nais.io users already exist in Zitadel (`auth.nais.io`), which is the source of truth for them (see nais/api `docs/nais_io_users.md`). The nais CLI already logs in with PKCE against it.
- Fasit already validates external bearer tokens in-process with `go-oidc` (GitHub OIDC on `/github/deployment`, KSA tokens on `fasitd.nais.io`), so a dedicated host without IAP is an established pattern.

## Considered options

**IAP programmatic access with a desktop OAuth client.** Smallest change in Fasit, keeps Google as the only identity path. Rejected: client secret distributed to CLIs, manual console setup on a backend shared with four other services, no roles, and awkward login UX.

**IAP with service-account impersonation.** No OAuth client needed and fits JITA-style elevation. Rejected for human use: Fasit would see the service account, not the person.

**Accept tokens issued to the nais CLI client.** No separate login. Rejected: Fasit would trust every token minted for the nais CLI, and audience and access could not be managed independently.

**Reuse `fasit-deploy.nais.io` as the API hostname.** Zero extra DNS/ingress. Rejected: the hostname is tied to the retired "deploy" framing and would leak into `narc` and future clients. Introducing `fasit-api.nais.io` and migrating the deploy GitHub Action over time gives a clean, unified API with no breaking changes.

**Dedicated `fasit-api.nais.io` with multi-issuer auth (Zitadel + GitHub OIDC) and per-route authorization.** Chosen: one consistent `/api/v1` API using domain terminology (`assignments`), smooth CLI login with real user identity, room for Zitadel roles when human writes are added, and a clean migration path off `/github/deployment`.

## Key decisions

- **Separate host and listener, API routes only.** `fasit-api.nais.io` routes only `/api/v1` (`Prefix`) to a dedicated HTTP listener (`API_HTTP_BIND_ADDRESS`, default `:8081`) with its own ClusterIP Service and handler chain. UI routes, IAP auth, `/metrics`, `/api/tenants` and legacy `/github/deployment` are not mounted on that listener and can never be reached on the API host.
- **Start on `internal-haproxy`.** `fasit-api.nais.io` starts on `internal-haproxy` (reachable via internal networking such as NetBird, alongside `fasit-deploy.nais.io`). Moving it to `external-haproxy` later is a chart and load balancer change without touching auth or routing.
- **Multi-issuer bearer auth, fail-fast.** Every `/api/v1` route requires `Authorization: Bearer <JWT>`. The middleware peeks the unverified `iss` claim only to select the matching configured `go-oidc` verifier, which then cryptographically verifies signature (JWKS), `iss`, `exp`, and issuer-specific claims. Unknown issuers or invalid tokens fail fast with `401`; valid tokens failing org/owner checks fail with `403`.
  - **Zitadel (`https://auth.nais.io`):** Project `fasit` in the nais organization with a native (PKCE, refresh token) application for `narc`, configured with `OIDC_TOKEN_TYPE_JWT` access tokens. `narc` requests `urn:zitadel:iam:org:project:id:<fasit project ID>:aud` and `urn:zitadel:iam:user:resourceowner`. Fasit verifies `aud` contains `ZITADEL_PROJECT_ID` and `urn:zitadel:iam:user:resourceowner:id == ZITADEL_ORG_ID`. Standard Zitadel JWT access tokens do not include `email` unless a Complement Token Action adds it; Fasit records `email` in the request context when present and falls back to `zitadel:<sub>` otherwise.
  - **GitHub OIDC (`https://token.actions.githubusercontent.com`):** Verifies signature against GitHub's JWKS, requires `aud` to match `GITHUB_OIDC_AUDIENCE` (default `https://fasit-api.nais.io`), and requires `repository_owner == "nais"`. Records `<actor>@<repository>/<run_id>` in the request context (matching the audit actor format from `/github/deployment`).
- **Lazy OIDC discovery for startup resilience.** OIDC provider discovery runs lazily on first token verification (and retries on failure, returning `503` while unavailable) rather than blocking server startup, so a temporary Zitadel outage cannot crash-loop Fasit or take down the IAP UI and GitHub OIDC deploys.
- **Explicit per-route authorization by principal.**
  - Read endpoints (`GET /api/v1/environments`, `GET /api/v1/features`, `GET /api/v1/features/{feature}`, `GET /api/v1/features/{feature}/versions`, `GET /api/v1/features/{feature}/assignments`, `GET /api/v1/features/{feature}/environments`, `GET /api/v1/assignments`): allowed for Zitadel principals (any active nais.io user in v1).
  - `GET /api/v1/assignments/{id}`: allowed for both Zitadel and GitHub OIDC principals (so workflows can poll assignment state).
  - `POST /api/v1/assignments`: allowed for GitHub OIDC principals (`repository_owner == "nais"`). Zitadel write access is deferred until Zitadel project roles (e.g. `fasit:admin`) are introduced.
- **Safe rollout before Zitadel is provisioned.** Partial Zitadel configuration fails startup fast. When none of `ZITADEL_ISSUER`, `ZITADEL_PROJECT_ID`, `ZITADEL_ORG_ID` are set (and `INSECURE_SKIP_PROXY` is false), Fasit logs a warning and starts `/api/v1` with only the GitHub OIDC verifier enabled — Zitadel tokens are rejected fail-closed with `401` while `main` stays deployable before terraform provisions the Zitadel env vars.
- **No secrets or helm values.** Responses never contain config values, environment values or rendered helm values. Environment metadata is limited to explicitly whitelisted non-secret fields (e.g. GCP project ID).
- **Label filtering deferred past iteration 1.** The first iteration exposes `/api/v1` without `?label=key=value` query filtering. Label selection (matching assignment containment semantics) will be added once the API is live.
- **API v1 resources (GUI-aligned hierarchy, no "deployment" concept).** Structured to mirror the Fasit UI so a CLI (in `narc` or a standalone Fasit CLI) can grow naturally onto sub-resources (e.g. per-environment status/config):
  - `GET /api/v1/environments`: tenant, name, kind, labels, reconcile flag, GCP project ID.
  - `GET /api/v1/features`, `GET /api/v1/features/{feature}`: features with latest version, metadata and active assignment count.
  - `GET /api/v1/features/{feature}/versions`: available chart versions for a feature.
  - `GET /api/v1/features/{feature}/assignments`: active assignments for a feature.
  - `GET /api/v1/features/{feature}/environments`: per assigned environment the winning version, rollout status and latest decision.
  - `GET /api/v1/assignments`: active assignments across features (filterable by `?feature=`).
  - `GET /api/v1/assignments/{id}`: single assignment metadata and aggregated reconcile state.
  - `POST /api/v1/assignments`: create a new feature assignment from an OCI chart version and target labels, triggering reconciliation.
- **Migration off legacy endpoints.** `/github/deployment` and `GET /api/tenants` on `fasit-deploy.nais.io` remain untouched until the deploy GitHub Action and any `/api/tenants` consumers have migrated to `fasit-api.nais.io/api/v1`, after which `fasit-deploy.nais.io` and the legacy handlers can be removed.

## Consequences

- Starting on `internal-haproxy` keeps the API off the public internet while operators connect over internal networking (e.g. NetBird); moving it to `external-haproxy` later is a chart and load balancer change without touching auth or routing.
- Consolidating deploy creation into `POST /api/v1/assignments` retires the legacy "deployment" terminology in the API and gives Fasit one consistent programmatic surface.
- Zitadel becomes part of the operator access path. If it is unavailable, the IAP-protected UI remains the fallback, and GitHub OIDC deploys continue independently.
- Revoking a nais.io user's access requires deactivating them in Zitadel; suspending them in Google Workspace alone is not sufficient for this API.
- The Kubernetes Ingress and Service live in `charts/fasit/`; the Zitadel project/application, terraform env vars (`fasit-env-vars-from-terraform`), internal DNS setup, and updating the deploy GitHub Action live outside this repository.
