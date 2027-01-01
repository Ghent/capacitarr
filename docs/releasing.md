# Release Workflow

Capacitarr uses a tag-triggered release pipeline powered by [git-cliff](https://git-cliff.org/), [GoReleaser](https://goreleaser.com/), and GitHub Actions. Releases follow [Semantic Versioning](https://semver.org/) and are driven by [Conventional Commits](https://www.conventionalcommits.org/).

## How It Works

### Tag-Triggered Releases

Releases are created when you push a `v*` tag to the repository. The CI pipeline then:

1. **Extracts release notes** — takes the upgrade notes and highlights for the tagged version from `CHANGELOG.md`, and stops if there is no section for it
2. **Builds cross-compiled binaries** — GoReleaser compiles `linux/amd64` and `linux/arm64` binaries with the frontend SPA embedded
3. **Creates a GitHub release** — with binary archives and checksums attached as downloadable assets
4. **Pushes Docker images** — multi-arch images (`linux/amd64` + `linux/arm64`) to GHCR and Docker Hub
5. **Sends release notification** — posts to Discord via webhook

GoReleaser is configured with `prerelease: auto`. Tags with a SemVer pre-release suffix (`-rc.1`, `-beta`, `-alpha`) become GitHub pre-releases and are not marked Latest. Stable tags remain full releases.

The Release workflow also uses a per-tag concurrency group (`release-${{ github.ref }}`, `cancel-in-progress: true`). A tag push can be delivered twice; without this, two workflows race and GoReleaser fails uploading assets that already exist.

### On Every Push and PR

The standard CI pipeline runs on every push and pull request:

- **Lint** — `golangci-lint` + ESLint
- **Test** — Go tests + frontend tests
- **Security** — `govulncheck` + `pnpm audit` + Trivy (filesystem + image) + Gitleaks + Semgrep
- **Build** — Docker multi-arch smoke test (build only, no push)

## Release Workflow

### What the Release Notes Cover

| Release | Notes cover | Example |
|---------|-------------|---------|
| Release candidate | Changes since the previous release of any kind | `v3.6.0-rc.2`: since `v3.6.0-rc.1` |
| Stable | All changes since the previous stable release | `v3.6.0`: since `v3.5.0` |

A stable section replaces the sections of its release candidates in `CHANGELOG.md`. Their GitHub release pages keep their own notes.

The GitHub release page is made from the section in `CHANGELOG.md` by `scripts/release-notes.sh`:

- **With a Highlights heading:** everything above `## What's Changed`, and a link to the full changelog. The commit list stays in `CHANGELOG.md`.
- **Without one, as in a release candidate:** the whole section, and the link.

### Step-by-Step

You need [git-cliff](https://git-cliff.org/) 2.12.0 and npm.

1. **Create a branch** from an up-to-date `main`, such as `chore/release-v3.6.0`. `git cliff --ignore-tags=- --unreleased --bumped-version` shows the next stable version.
2. **Prepare the release:**

   ```bash
   npm run release          # stable release
   npm run release -- rc    # release candidate
   ```

   This runs `scripts/release.sh`. It works out the version, adds the new section to `CHANGELOG.md`, and updates the `package.json` files. It does not commit or tag. Under the version heading, it puts a random quote from `scripts/release-quotes.txt` in small text. The Discord message shows the same quote.
3. **Review the section.** If users have to do something when they upgrade, add upgrade notes between the quote and the generated lists. Every breaking change needs one. Do not use icons, bold text, or lists in them:

   ```markdown
   ## [X.Y.Z] - YYYY-MM-DD

   <sub>*"The quote." — Character*</sub>

   One short paragraph about the most important thing to check after the upgrade.

   ### Recycle Bins in Radarr, Sonarr, Lidarr, and Readarr

   Short paragraphs: who is affected, what changed, and what to do.

   ## What's Changed in vX.Y.Z

   ### 🚀 Features
   ```

   Give each subject its own `###` heading. GitHub shows `####` headings at the size of normal text. The generated lists keep their icons.

   For a stable release, also add a `## Highlights in vX.Y.Z` section above `## What's Changed`: a few plain-language points about what users will notice. Remove entries for changes users cannot notice from the list. Check the result with `scripts/release-notes.sh vX.Y.Z`.
4. **Run a DAST scan** and record it, as described in [`security/zap-scan.md`](security/zap-scan.md). Keep only the last report for each release.
5. **Run `make ci`**, commit as `chore(release): vX.Y.Z`, and merge the pull request.
6. **Tag the merged commit on `main`.** This publishes the release:

   ```bash
   git switch main && git pull
   git tag vX.Y.Z
   git push origin vX.Y.Z
   ```

If other changes are merged after step 2, discard the prepared files and run it again. Keep a copy of any upgrade notes.

## Semantic Versioning

Version numbers follow the `MAJOR.MINOR.PATCH` format. The version bump is determined automatically from the commit messages since the last stable release:

| Commit Type | Version Bump | Example |
|-------------|-------------|---------|
| `feat:` | **MINOR** (0.1.0 → 0.2.0) | `feat: add disk group filtering` |
| `fix:` | **PATCH** (0.1.0 → 0.1.1) | `fix: correct capacity calculation` |
| `docs:` | **PATCH** (0.1.0 → 0.1.1) | `docs: update deployment guide` |
| `refactor:` | **PATCH** (0.1.0 → 0.1.1) | `refactor: simplify poller logic` |
| `perf:` | **PATCH** (0.1.0 → 0.1.1) | `perf: optimize database queries` |
| `chore:` | **PATCH** (0.1.0 → 0.1.1) | `chore: update dependencies` |
| Any type with `BREAKING CHANGE:` footer or `!` | **MAJOR** (0.1.0 → 1.0.0) | `feat!: redesign API endpoints` |

### Skipped Types

Use one of these types, not `fix`, for a change that users cannot notice, such as an internal cleanup or an update to the documentation site.

The following commit types are excluded from the changelog but still count toward version determination:

- `docs` — documentation changes
- `refactor` — code refactoring
- `chore` — maintenance tasks (including `chore(release)`)
- `test` — test additions/changes
- `ci` — CI/CD pipeline changes
- `style` — code style/formatting changes
- `build` — build system changes

## Version Display

Version information flows to the UI through two paths:

1. **Backend (API version)** — injected via `-ldflags` at build time into `main.go` variables (`version`, `commit`, `buildDate`). Exposed at `GET /api/v1/version`. Displayed in the navbar as "API vX.Y.Z" and on the help page.

2. **Frontend (UI version)** — read from `frontend/package.json` at build time via `nuxt.config.ts` → `runtimeConfig.public.appVersion`. Displayed in the navbar as "UI vX.Y.Z" and on the help page.

Both `package.json` files must be updated during the release prep step for the UI to display the correct version.

## git-cliff Configuration

The changelog is configured in [`cliff.toml`](../cliff.toml) at the project root. Key settings:

- **Conventional commits parsing** — only conventional commit messages are included
- **Commit grouping** — user-facing commits are organized by type with emoji prefixes:
  - 🚀 Features (`feat`)
  - 🐛 Bug Fixes (`fix`)
  - ⚡ Performance (`perf`)
  - 🛡️ Security (commits with "security" in the body)
  - ◀️ Revert (`revert`)
- **Skipped from changelog** — `docs`, `refactor`, `chore`, `test`, `ci`, `style`, `build`
- **Skipped single commits** — listed by full hash in [`.cliffignore`](../.cliffignore), for example because a feature was held back
- **Commit links** — each changelog entry links to the commit on GitHub
- **Sorted oldest-first** — commits within each group appear in chronological order

## CI Pipeline Jobs

### On Every Push and PR

These jobs are defined in `.github/workflows/ci.yml`. Lint and test jobs run in parallel; build and security jobs run after lint+test pass.

| Job | Group | Tool / Action | Purpose |
|-----|-------|---------------|---------|
| `lint-go` | lint | `golangci/golangci-lint:v2.11.4` Docker image | Go linting |
| `lint-frontend` | lint | pnpm + Node.js 24 | ESLint + Prettier + TypeScript typecheck |
| `test-go` | test | Go 1.26 | Go unit tests |
| `test-frontend` | test | pnpm + Vitest | Frontend unit tests |
| `build-docker` | build | `docker/setup-buildx-action` | Multi-arch Docker smoke test (no push) |
| `security-govulncheck` | security | `govulncheck` | Go vulnerability check |
| `security-pnpm-audit` | security | `pnpm audit --ignore-registry-errors` | npm dependency audit (see `SECURITY.md` for registry 410 workaround) |
| `security-trivy` | security | `aquasecurity/trivy-action@v0.35.0` (Trivy v0.69.3) | Filesystem CVE scan (backend + frontend) |
| `security-trivy-image` | security | `aquasecurity/trivy-action@v0.35.0` (Trivy v0.69.3) | Docker image CVE scan |
| `security-gitleaks` | security | `gitleaks/gitleaks-action` | Git secrets detection |
| `security-semgrep` | security | `semgrep/semgrep:1.155.0` | Static analysis (SAST) |

### On Tag Push (`v*`)

These jobs are defined in `.github/workflows/release.yml`.

| Job | Tool / Action | Purpose |
|-----|---------------|---------|
| `changelog` | `scripts/release-notes.sh` | Make the release page text from `CHANGELOG.md` |
| `goreleaser` | `goreleaser/goreleaser-action@v6` (GoReleaser v2.14.1) | Cross-compile binaries, create GitHub Release with assets |
| `verify-release-notes` | `gh`, `diff` | Fail if the published notes differ from the extracted ones |
| `docker-build` | `docker/setup-buildx-action` + GHCR login | Build and push multi-arch Docker images to GHCR |
| `docker-mirror-dockerhub` | `crane copy` | Mirror from GHCR to Docker Hub (`continue-on-error`) |
| `discord-notify` | `scripts/discord-release-notify.sh` | Send release notification to Discord (`continue-on-error`) |

## Release Artifacts

Each release produces:

| Artifact | Description |
|----------|-------------|
| `capacitarr_X.Y.Z_linux_amd64.tar.gz` | Linux x86_64 binary + README + LICENSE + CHANGELOG |
| `capacitarr_X.Y.Z_linux_arm64.tar.gz` | Linux ARM64 binary + README + LICENSE + CHANGELOG |
| `checksums.txt` | SHA-256 checksums for all archives |
| Docker image (multi-arch) | Published to GHCR and Docker Hub (see below) |

### Docker Registries

Docker images are published to two registries using a build-then-mirror pipeline:

| Registry | Image Path | Role |
|----------|-----------|------|
| GHCR | `ghcr.io/ghent/capacitarr` | Source of truth (built + pushed first) |
| Docker Hub | `ghentstarshadow/capacitarr` | Mirrored via `crane copy` |

The build job pushes to GHCR. A mirror job then uses [`crane copy`](https://github.com/google/go-containerregistry/tree/main/cmd/crane) to replicate the multi-arch manifest to Docker Hub. The mirror job has `continue-on-error: true` — if Docker Hub is down, the workflow shows a warning but does not fail.

### Docker Image Tags

Every release is tagged with the exact version and `:latest`. Pre-release channels (alpha, beta) get a rolling channel tag. Stable releases get `:stable`, `:MAJOR`, and `:MINOR` convenience tags:

| Tag | Applied When | Meaning |
|-----|-------------|---------|
| `:1.0.0` or `:1.0.0-beta` | Every release | Immutable, pinned to exact version |
| `:latest` | Every release | Most recently built image, may include pre-releases |
| `:alpha` | Alpha releases (`*-alpha*`) | Rolling tag — always the latest alpha build |
| `:beta` | Beta releases (`*-beta*`) | Rolling tag — always the latest beta build |
| `:stable` | Stable releases only | Most recent non-pre-release version (recommended for production) |
| `:1`, `:1.0` | Stable releases only | Floating within stable release line |

Other pre-release suffixes (e.g., `-rc.1`) receive only the exact version and `:latest` tags.

All tags are available on both registries:

```
# GHCR (recommended)
docker pull ghcr.io/ghent/capacitarr:stable
docker pull ghcr.io/ghent/capacitarr:beta

# Docker Hub (no registry prefix needed)
docker pull ghentstarshadow/capacitarr:stable
docker pull ghentstarshadow/capacitarr:beta
```

## Prerequisites

For the release pipeline to work correctly:

1. **Use Conventional Commits** — all commits on `main` must follow the [Conventional Commits](https://www.conventionalcommits.org/) format. Non-conventional commits are filtered out.
2. **Tag from `main`** — releases are triggered by `v*` tags. Create tags only from the `main` branch.
3. **Commit changelog and version before tagging** — the release prep step (see workflow above) must be committed before creating the tag. The CI pipeline reads from the committed files.
4. **Repository secrets** — the following secrets must be configured in GitHub (Settings → Secrets and variables → Actions):

| Secret | Purpose |
|--------|---------|
| `DOCKERHUB_USERNAME` | Docker Hub login username (for mirroring) |
| `DOCKERHUB_TOKEN` | Docker Hub access token (Read & Write) |
| `DISCORD_WEBHOOK_URL` | Discord webhook URL for release notifications |

`GITHUB_TOKEN` is automatically provided by GitHub Actions — it handles GHCR authentication and GoReleaser GitHub Releases. No separate GHCR token is needed.
