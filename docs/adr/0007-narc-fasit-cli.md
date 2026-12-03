# Fasit CLI structure under `narc fasit`

We will expose Fasit's `/api/v1` (ADR 0006) to nais.io operators as a `narc fasit` subcommand tree following the conventions established in the `nais` CLI and `narc`. Commands use domain terminology from `CONTEXT.md` (`feature`, `assignment`, `environment`) and mirror the Fasit UI hierarchy, with Zitadel authentication scoped under `narc fasit auth`.

## Context

- ADR 0006 introduces `fasit-api.nais.io/api/v1` authenticated with Zitadel JWT access tokens for nais.io operators, giving programmatic read access to environments, features, versions, assignments, and per-environment rollout/decision status.
- `narc` is the existing Nais administrator CLI and shares the same CLI framework and conventions as `nais` (`defaults`, `--config`, `--non-interactive`, `--no-colors`, `-v/--verbose`, `noun verb` subcommands, singular resource names with plural aliases, `-o/--output table|json`).
- `narc` does not currently have a top-level `auth` command.
- We want a CLI layout that feels immediately familiar to `nais` / `narc` users, aligns with the Fasit UI and `/api/v1` resource model, and can grow cleanly when label filtering and Zitadel-authorized write operations (such as creating assignments) are added later.

## Considered options

**Standalone `fasit` CLI binary.** Keeps Fasit tooling independent of `narc`. Rejected for now: operators already have `narc` installed and configured, and adding another binary increases distribution and maintenance overhead.

**Top-level `narc auth` command.** Centralizes Zitadel login across `narc`. Deferred: no other `narc` command currently uses Zitadel, and ADR 0006 deliberately isolates the Fasit Zitadel project audience (`urn:zitadel:iam:org:project:id:<fasit project ID>:aud`). Starting under `narc fasit auth` keeps the auth scope explicit and self-contained.

**`feature status <feature>` instead of `feature environments <feature>`.** Mirrors `nais app status <app>` by emphasizing rollout and decision state. Rejected in favor of `feature environments <feature>` so the subcommands under `feature` match both the Fasit UI tabs and the `/api/v1/features/{feature}/environments` endpoint consistently.

**Only `assignment list --feature <feature>` (no `feature assignments <feature>`).** Avoids two ways to list a feature's assignments. Rejected: keeping `assignment list` for cross-feature listing (with optional `--feature`) while also offering `feature assignments <feature>` preserves UI symmetry when inspecting a specific feature.

## Key decisions

- **Command tree under `narc fasit`:**
  ```text
  narc fasit
  ├── auth
  │   ├── login                     # PKCE against auth.nais.io (fasit project audience)
  │   ├── logout                    # Remove stored Fasit credentials
  │   ├── status                    # Show current auth state
  │   └── print-access-token        # Print current Zitadel access token
  ├── environment (aliases: environments, env, envs)
  │   └── list                      # GET /api/v1/environments
  ├── feature (aliases: features)
  │   ├── list                      # GET /api/v1/features
  │   ├── get <feature>             # GET /api/v1/features/{feature}
  │   ├── versions <feature>        # GET /api/v1/features/{feature}/versions
  │   ├── assignments <feature>     # GET /api/v1/features/{feature}/assignments
  │   └── environments <feature>    # GET /api/v1/features/{feature}/environments (alias: envs)
  └── assignment (aliases: assignments)
      ├── list                      # GET /api/v1/assignments (?feature=...)
      └── get <id>                  # GET /api/v1/assignments/{id}
  ```
- **Follow `nais` / `narc` CLI conventions:**
  - Singular resource names with plural/short aliases.
  - Persistent `-o, --output table|json` flag on `narc fasit` (default `table`).
  - Respect global `narc` flags (`--non-interactive`, `--no-colors`, `-v/--verbose`) and `narc defaults` (e.g. overriding the default API URL `https://fasit-api.nais.io` for local development).
  - Domain terms match `CONTEXT.md` (`assignment`, `rollout`, `decision`; never "deployment").
- **Authentication under `narc fasit auth`:** Uses the Zitadel native PKCE client from ADR 0006. Commands refresh tokens silently when possible and may initiate interactive login when unauthenticated, while failing cleanly under `--non-interactive`.
- **Both cross-feature and feature-scoped assignment views:** `narc fasit assignment list` lists active assignments across all features (filterable with `--feature`), while `narc fasit feature assignments <feature>` mirrors the feature view in the Fasit UI.
- **Room for planned extensions without breaking changes:**
  - `-l, --label KEY=VALUE` (repeatable, matching `nais app list -l`) when label filtering is added to `/api/v1`.
  - `narc fasit assignment create <feature> <version> -l ...` when Zitadel project roles enable human writes to `POST /api/v1/assignments`.

## Consequences

- The CLI implementation lives in the `narc` repository; this ADR documents the agreed command contract alongside ADR 0006 in `fasit`.
- Operators get a predictable, UI-aligned CLI surface that requires no separate binary.
- If additional `narc` subcommands later adopt Zitadel authentication, `narc fasit auth` can either remain Fasit-scoped or be consolidated into a shared `narc auth` flow.
