# Security Policy

## Security Philosophy

Capacitarr is developed using AI-assisted coding ("vibe coding"). We believe this makes rigorous, transparent security practices **more important, not less**. Every line of code — whether human-written or AI-generated — passes through the same gauntlet of static analysis, dependency scanning, container scanning, and dynamic application security testing before it reaches a release.

This document is our commitment to transparency. Every security exception, suppression, and allowlist entry is individually documented with rationale — not hidden in config files. We want you to be able to audit our security posture yourself.

**We actively welcome independent security assessments.** If you run a scan, penetration test, or code review and find something, we want to hear about it. We will prioritize investigating and remediating any findings brought to our attention. See [Reporting a Vulnerability](#reporting-a-vulnerability) below for how to reach us.

## Supported Versions

Only the latest stable release receives security fixes. Pre-release versions (alpha, beta, RC) are not covered.

| Version | Supported |
|---------|-----------|
| Latest stable (4.x) | ✅ |
| Pre-release (RC, beta) | ❌ |

## Reporting a Vulnerability

If you discover a security vulnerability, please report it privately:

1. **GitHub:** Open a [security advisory](https://github.com/Ghent/capacitarr/security/advisories/new) (private by default)
2. **Email:** Send details to the project maintainer listed in [CONTRIBUTORS.md](CONTRIBUTORS.md)

**Do not** open a public issue for security vulnerabilities.

### What to Include

- Description of the vulnerability
- Steps to reproduce
- Affected version(s)
- Potential impact assessment
- Suggested fix (if you have one)

### Response Timeline

- **Acknowledgment:** Within 72 hours
- **Initial assessment:** Within 1 week
- **Fix release:** Dependent on severity; critical issues target a patch release within 2 weeks

## Security Model

Capacitarr is designed as a **self-hosted, single-instance** application for home lab environments. The security model reflects this:

### Authentication

- **Password authentication:** bcrypt-hashed passwords (cost factor 12)
- **Sessions:** HMAC-SHA256 signed JWTs that expire after 1 day by default (configurable to 7, 30, or 90), accepted only while a matching session is stored in the database. Logging out ends the session. Changing the password or username ends all of them. Set `JWT_SECRET` to keep sessions across restarts
- **API keys:** SHA-256 hashed before storage; plaintext shown once on generation and never stored
- **Single account:** there is one owner. Accounts that the `AUTH_HEADER` feature of earlier versions created are removed, or cannot sign in until the owner sets a password
- **OIDC (optional, experimental):** authorization code flow with PKCE, state, and nonce. Only the subject in `OIDC_ALLOWED_USER` can sign in, and gets the same stored session as a password login. Password login stays available
- **Password reset:** `capacitarr reset-password` runs in the container and needs an interactive terminal, so only someone with access to the server can use it. The password is never an argument, displayed, or logged
- **Login rate limit:** 10 attempts per connecting address per 15 minutes. `X-Forwarded-For` is ignored

### Data Protection

- **Integration API keys:** Stored in plaintext in the SQLite database. This is an accepted trade-off: full encryption-at-rest would require a master key, adding complexity with minimal practical benefit when the database file is on a user-owned machine. Ensure the `/config` volume has restrictive file permissions (`chmod 600`)
- **API key masking:** Integration API keys are masked in all API responses (only last 4 characters visible)
- **Cookie security:** Set `SECURE_COOKIES=true` when serving over HTTPS

### Network Security

- **SSRF protection:** All user-provided URLs are validated to use HTTP or HTTPS schemes only
- **CORS:** Same-origin by default; explicit `CORS_ORIGINS` configuration required for cross-origin access
- **Rate limiting:** Three endpoints are rate-limited per IP address to prevent abuse:
  - Login: 10 attempts per 15-minute window
  - Integration connection test: 30 attempts per 5-minute window
  - Engine manual run: 5 attempts per 5-minute window
- **Response body limits:** Upstream API responses are capped at 64 MiB via `io.LimitReader` to prevent denial-of-service from oversized responses
- **Security headers:** All responses include:
  - `Content-Security-Policy` — restricts resource loading to same-origin with per-request cryptographic nonces for inline scripts (script-src uses nonce-based allowlisting; font-src, frame-ancestors, base-uri, form-action are same-origin; connect-src also allows `https://plex.tv`, which "Sign in with Plex" contacts from the browser)
  - `Strict-Transport-Security` — HSTS with 2-year max-age (only when `SECURE_COOKIES=true`)
  - `X-Content-Type-Options: nosniff`
  - `X-Frame-Options: DENY`
  - `Referrer-Policy: strict-origin-when-cross-origin`
  - `Permissions-Policy: camera=(), microphone=(), geolocation=()`
  - `Cross-Origin-Opener-Policy: same-origin-allow-popups` — "Sign in with Plex" has to see when its window is closed
  - `Cross-Origin-Resource-Policy: same-origin`
  - `X-Permitted-Cross-Domain-Policies: none`

### CI Security Scanning (SAST + SCA)

Every push and pull request is scanned by 7 static security tools. **All are blocking** — failures prevent merge. Run all scans locally with: `make security:ci`

#### Tool Inventory

| Tool | Type | What It Catches | CI Job | Blocking? |
|------|------|-----------------|--------|-----------|
| **gosec** | SAST (Go) | SQL injection, hardcoded credentials, weak crypto, insecure TLS, SSRF | `lint:go` (via golangci-lint) | ✅ Yes |
| **govulncheck** | SCA (Go) | Known vulnerabilities in Go dependencies (call-graph analysis) | `security:govulncheck` | ✅ Yes |
| **pnpm audit** | SCA (Node.js) | Known vulnerabilities in npm/pnpm dependencies | `security:pnpm-audit` | ✅ Yes (see [Temporary Workarounds](#temporary-workarounds--pnpm-audit-registry-410)) |
| **Trivy (FS)** | SCA (multi-lang) | Filesystem scan for Go module + Node.js dependency CVEs (HIGH/CRITICAL) | `security:trivy` | ✅ Yes |
| **Trivy (image)** | Container scan | Alpine OS packages + binary CVEs in the Docker image | `security:trivy-image` | ✅ Yes |
| **Gitleaks** | Secret scanning | Accidentally committed API keys, passwords, tokens in git history | `security:gitleaks` | ✅ Yes |
| **Semgrep** | SAST (multi-lang) | The auto config rule set across all Go and Vue/TypeScript source files, plus YAML, Dockerfile, and Bash | `security:semgrep` | ✅ Yes |

#### Gitleaks Configuration (`.gitleaks.toml`)

Gitleaks scans the entire git history for accidentally committed secrets. The following paths are allowlisted because they contain **intentional example/test credentials**, not real secrets:

| Allowlisted Path Pattern | Reason |
|--------------------------|--------|
| `*_test.go` | Go test files contain fake API keys (`valid-api-key-12345`, `secret12345678`) and test JWT tokens used as fixtures in middleware, integration, and auth tests |
| `docs/reference/api/` | API documentation contains example JWT tokens (`eyJhbGciOiJIUzI1NiIs...`) and example API keys (`ck_a1b2c3d4e5f6...`) in curl command examples |
| `docs/plans/` | Historical plan files in git history may reference example credentials in design discussions |

**All allowlisted patterns are documented in `.gitleaks.toml` with rationale.** Gitleaks remains active for all production source code, configuration files, and scripts.

#### Semgrep Configuration (`.semgrepignore` and `nosemgrep`)

Semgrep scans all Go and Vue/TypeScript source files (every file tracked by git except the marketing site and GitHub Actions workflow YAML). Test files, utility files, and all production code are scanned.

**`.semgrepignore` exclusion — 2 directories:**

| Excluded Path | Files | Reason |
|---------------|-------|--------|
| `site/` | 37 files | Completely separate Nuxt Content marketing website with its own `package.json`, dependencies, and deployment. Has no authentication, no database, no API. The `ProseCode.vue` component uses `v-html` to render Mermaid SVG diagrams generated by the Mermaid library from trusted markdown — not user input. Would require its own security review. |
| `.github/workflows/` | 2 files | Semgrep auto rule `github-actions-mutable-action-tag` requires SHA-pinning every `uses:` step. That is a CI policy change and is not applied without explicit approval. Application source remains fully scanned. |

**Files skipped by Semgrep's built-in 1 MB size limit:** none. The unused root `screenshots/*.png` duplicates were removed; marketing shots live as WebP under `site/public/screenshots/` (the `site/` tree is already excluded above).

**Inline `nosemgrep` annotations — every suppressed finding with rationale:**

| File | Line | Semgrep Rule | Rationale |
|------|------|-------------|-----------|
| `backend/internal/testutil/testutil.go` | 247 | `go.jwt-go.security.jwt.hardcoded-jwt-key` | `TestJWTSecret` is a test-only constant used to sign JWT tokens in unit tests. It is never used in production code. |
| `backend/routes/auth.go` | 92 | `go.lang.security.audit.net.cookie-missing-secure` | The `Secure` flag is set to `cfg.SecureCookies` which evaluates to `true` when `SECURE_COOKIES=true`. Semgrep cannot evaluate runtime configuration. |
| `backend/routes/auth.go` | 106 | `cookie-missing-httponly`, `cookie-missing-secure` | The `authenticated` cookie is intentionally non-HttpOnly so the Vue SPA can detect auth state via JavaScript. It contains no secrets (just the string `"true"`). The JWT cookie (which holds the actual token) IS HttpOnly. `Secure` is conditional as above. |
| `backend/routes/middleware_test.go` | 130 | `go.jwt-go.security.jwt.hardcoded-jwt-key` | Test intentionally signs a JWT with the wrong secret (`"wrong-secret"`) to verify the middleware rejects tokens signed with incorrect keys. |
| `backend/routes/middleware_test.go` | 233 | `cookie-missing-httponly`, `cookie-missing-secure` | Test request attaches a JWT cookie to simulate browser behavior. HttpOnly/Secure are server-side attributes set when the cookie is issued by the login handler, not when the browser sends the cookie back. |
| `backend/routes/oidc_test.go` | 98, 99, 239 | `go.jwt-go.security.jwt-none-alg.jwt-go-none-algorithm` | Test signs an ID token with the `none` algorithm to verify that the OIDC sign-in rejects unsigned tokens. |
| `backend/routes/oidc_test.go` | 103 | `go.jwt-go.security.jwt.hardcoded-jwt-key` | The fake provider can sign a token with its test-only client secret, to verify that the OIDC sign-in rejects it. Never used in production code. |
| `frontend/app/composables/useEventStream.ts` | 214 | `unsafe-formatstring` | Template literal in `console.warn` uses `eventType` which is an internal SSE event type name from the server's event bus, not user-supplied input. |
| `frontend/app/pages/help.vue` | 75 | `avoid-v-html` | HTML is pre-rendered at build time by the Vite announcements plugin from developer-authored markdown files in `frontend/announcements/`. Content is never user-supplied; it ships with each release and is version-controlled. |

**Inline `nolint` annotations — every suppressed golangci-lint finding with rationale:**

| File | Line | Linter Rule | Rationale |
|------|------|-------------|-----------|
| `backend/internal/cache/cache_test.go` | 185 | errcheck | Deliberate: testing concurrent cache access, return value intentionally ignored |
| `backend/cmd/testlab/seed.go` | 105 | gosec G704 | Test tool, not part of the released app. The URL is a flag set by whoever runs it |
| `backend/cmd/testlab/seed.go` | 110 | gosec G704 | Test tool, not part of the released app. The URL is a flag set by whoever runs it |
| `backend/internal/db/db.go` | 182 | gosec G201 | `fmt.Sprintf("PRAGMA table_info(%s)", table)` — table name is a hardcoded string from within the function, never user input |
| `backend/internal/engine/score_test.go` | 29 | unparam | `value` is always 10 in tests but the parameter documents intent for the helper function |
| `backend/internal/events/sse_broadcaster.go` | 262 | errcheck | `json.Marshal` of a `string` value cannot fail |
| `backend/internal/integrations/arr_helpers.go` | 246 | gosec G704 | URL is from admin-configured integration settings, not user-tainted |
| `backend/internal/integrations/httpclient.go` | 81 | gosec G704 | URL is from admin-configured integration settings, not user-tainted |
| `backend/internal/integrations/httpclient.go` | 89 | gosec G706 | Sanitized URL, HTTP status code, and duration are safe to log |
| `backend/internal/integrations/httpclient.go` | 137 | gosec G704 | URL is from admin-configured integration settings, not user-tainted |
| `backend/internal/integrations/httpclient.go` | 188 | gosec G704 | URL is from admin-configured integration settings, not user-tainted |
| `backend/internal/integrations/httpclient.go` | 233 | gosec G704 | URL is from admin-configured integration settings, not user-tainted |
| `backend/internal/integrations/jellystat_test.go` | 11 | gosec G101 | `testJellystatAPIKey` is a test fixture constant, not a real credential |
| `backend/internal/integrations/plex.go` | 243 | exhaustive | Plex API only returns `movie`, `show`, `season`, and `episode` media types |
| `backend/internal/integrations/sonarr.go` | 164 | exhaustive | Sonarr integration only handles `show` and `season` types |
| `backend/internal/integrations/sonarr.go` | 212 | gosec G704 | URL is from admin-configured integration settings, not user-tainted |
| `backend/internal/notifications/httpclient.go` | 52 | gosec | URL is from admin-configured webhook notification settings |
| `backend/internal/services/notification_dispatch_test.go` | 327 | dupl | Test structure intentionally similar to related dispatch tests |
| `backend/internal/services/notification_dispatch_test.go` | 348 | dupl | Test structure intentionally similar to related dispatch tests |
| `backend/internal/services/poster_overlay.go` | 419 | gosec G107 | URL is from *arr metadata (PosterURL → TMDb CDN), not user input |
| `backend/internal/services/schema.go` | 218 | gosec G201 | `fmt.Sprintf("PRAGMA table_info(%s)", tableName)` — table name is a hardcoded string from within the service, never user input |
| `backend/internal/services/version.go` | 153 | gosec | URL is set at construction time (`DefaultGitHubReleasesURL`), not user-tainted |
| `backend/routes/auth.go` | 92 | gosec | `Secure` flag conditionally set via `cfg.SecureCookies` — not all self-hosted environments use HTTPS. Also suppresses Semgrep (see nosemgrep table above) |
| `backend/routes/auth.go` | 106 | gosec | `HttpOnly` intentionally `false`: cookie contains no secrets (just `"true"`), allows SPA auth state detection. `Secure` conditional as above. Also suppresses Semgrep (see nosemgrep table above) |
| `backend/routes/security_test.go` | 194 | gosec G101 | Test fixture API key in integration creation request body, not a real credential |

**Semgrep partial-parse warnings** (files that are scanned but where Semgrep's parser can't fully parse certain syntax):

| File | Parsed | Unparsed Lines | Reason |
|------|--------|----------------|--------|
| `Dockerfile` | ~45% | Lines 29-62 (multi-stage build args + `RUN` commands) | Semgrep's Dockerfile parser has limited support for complex `ARG`/`RUN` syntax. The important security-relevant parts (base images, package installs) are parsed. |
| `frontend/nuxt.config.ts` | ~99.5% | <1% of lines | Complex TypeScript config structure; nearly fully parsed. |
| `scripts/docker-build.sh` | ~97% | ~3% | Shell script parsing limitation. |
| `scripts/docker-mirror.sh` | ~94% | ~6% | Shell script parsing limitation. |

### Dynamic Application Security Testing (DAST)

In addition to static analysis, Capacitarr is tested with [OWASP ZAP](https://www.zaproxy.org/) — the industry-standard open-source DAST tool. ZAP makes real HTTP requests with attack payloads against a running instance, testing for the OWASP Top 10 and 50+ additional vulnerability categories.

Run locally: `make security:zap`. It logs in to a throwaway build with seeded data, attacks every operation in the OpenAPI spec, and fails if an operation was missed or returned a server error. Follow [`docs/security/zap-scan.md`](docs/security/zap-scan.md) to interpret and record the results.

**Latest baseline (2027-01-02, before v4.2.3):** 120 rules, **120 PASS, 0 FAIL, 0 WARN**, with 88 of 94 API operations attacked. The other six are listed with reasons in `scripts/zap/check_coverage.py`. OIDC was not configured, so its sign-in flow is covered by Go tests instead.

Baselines before 2026-12-23 did not log in or load the OpenAPI spec, so they covered little of the API.

| Category | Tests | Result |
|----------|-------|--------|
| SQL Injection (6 database engines) | 6 | ✅ All PASS |
| Cross-Site Scripting (Reflected, Persistent, DOM) | 5 | ✅ All PASS |
| Remote Code/Command Execution | 5 | ✅ All PASS |
| Server-Side Attacks (XXE, SSTI, SSRF, SOAP) | 6 | ✅ All PASS |
| Path Traversal & File Disclosure | 5 | ✅ All PASS |
| Known CVEs (Log4Shell, Spring4Shell) | 4 | ✅ All PASS |
| Infrastructure (Buffer Overflow, CRLF, Cloud Metadata) | 16 | ✅ All PASS |
| Authentication & Session | 3 | ✅ All PASS |
| Security Headers & Configuration | 17 | ✅ All PASS |
| Information Disclosure | 12 | ✅ All PASS |
| Transport Security | 5 | ✅ All PASS |
| Passive Authentication & Session | 5 | ✅ All PASS |
| Known Vulnerabilities & Miscellaneous | 20 | ✅ All PASS |
| Cross-Site & Redirect Attacks (Passive) | 8 | ✅ All PASS |
| Unexpected Content-Type | 1 | Excluded outside `/api/v1/` (SPA fallback) |

The full test-by-test breakdown with rule IDs is in [`docs/security/zap-baseline-20270102.md`](docs/security/zap-baseline-20270102.md). Previous baselines: [2027-01-01, before v4.2.2](docs/security/zap-baseline-20270101-2.md), [2027-01-01, before v4.2.1](docs/security/zap-baseline-20270101.md), [2026-12-31](docs/security/zap-baseline-20261231.md), [2026-12-29](docs/security/zap-baseline-20261229.md), [2026-12-23](docs/security/zap-baseline-20261223.md), [2026-05-29](docs/security/zap-baseline-20260529.md), [2026-04-06](docs/security/zap-baseline-20260406.md), [2026-03-24](docs/security/zap-baseline-20260324.md), [2026-03-23](docs/security/zap-baseline-20260323.md), [2026-03-16](docs/security/zap-baseline-20260316.md), [2026-03-10](docs/security/zap-baseline-20260310.md).

**Testing cadence:** Run DAST scanning (`make security:zap`) before each release, after significant code changes affecting HTTP handlers or authentication, and periodically as part of routine security hygiene. The baseline should be updated in this document after each scan.

### Temporary Workarounds — pnpm audit Registry 410

As of 2026-04-15, the npm registry retired both legacy audit endpoints (`/-/npm/v1/security/audits` and `/-/npm/v1/security/audits/quick`), returning HTTP 410 Gone. This breaks `pnpm audit` on all pnpm 10.x versions and 11.0.0-rc.0. The upstream fix is tracked in [pnpm/pnpm#11265](https://github.com/pnpm/pnpm/issues/11265).

**Workaround applied:** The `--ignore-registry-errors` flag has been added to `pnpm audit` in both the Makefile (`security:ci` target) and `.github/workflows/ci.yml` (`security-pnpm-audit` job). This prevents the 410 response from failing the CI pipeline.

**Impact on security posture:** Minimal. The `--ignore-registry-errors` flag means `pnpm audit` will pass even if the registry is unreachable, but **Trivy filesystem scanning** (`security:trivy`) independently scans all Node.js dependencies for HIGH/CRITICAL CVEs using the same vulnerability databases. The `pnpm.overrides` policy (see below) continues to enforce patched dependency versions at install time.

**When to remove:** Once pnpm ships a release that uses the new bulk advisory endpoint (`/-/npm/v1/security/advisories/bulk`), remove the `--ignore-registry-errors` flag from the Makefile and CI workflow, and delete this section.

### Dependency Override Policy (`pnpm.overrides`)

When transitive npm dependencies have known vulnerabilities but the upstream parent package (e.g., Nuxt, ESLint) has not yet released an update with a patched version, we use `pnpm.overrides` to force the patched version. Both Node.js workspaces — `frontend/package.json` (the application SPA) and `site/package.json` (the documentation/marketing website) — maintain their own override blocks, since they have independent dependency trees and lockfiles. This ensures:

- The `security:pnpm-audit` CI job continues to enforce **zero known vulnerabilities** as a blocking gate
- Shipped Docker images contain patched dependency versions, not just silenced findings
- The security posture is not weakened by `allow_failure` or audit `--ignore` flags

**Current overrides** (as of 2026-12-30). Rows marked `site/` apply only to that workspace; the rest are in `frontend/`:

| Package | Override | Advisory | Severity | Upstream Dep |
|---------|----------|----------|----------|--------------|
| `glob` | `^15.0.5` (for >=11.0.0 <15.0.5) | [GHSA-3g3m-2fjr-6pw4](https://github.com/advisories/GHSA-3g3m-2fjr-6pw4), [GHSA-qxr8-q827-836c](https://github.com/advisories/GHSA-qxr8-q827-836c), [GHSA-ph72-6qx5-m2gq](https://github.com/advisories/GHSA-ph72-6qx5-m2gq) | Moderate | `@vue/test-utils > js-beautify`, `nuxt > nitropack > @vercel/nft` |
| `minimatch` | `^11.0.8` (for >=10.0.0 <11.0.8) | [GHSA-g3hv-75wg-m249](https://github.com/advisories/GHSA-g3hv-75wg-m249), [GHSA-c859-jr93-m5j4](https://github.com/advisories/GHSA-c859-jr93-m5j4) | Moderate | `@vue/test-utils > js-beautify > editorconfig`, `@typescript-eslint/typescript-estree` |
| `tar` | `^8.0.2` (for <8.0.2) | [GHSA-7c32-79xj-j3jp](https://github.com/advisories/GHSA-7c32-79xj-j3jp), [GHSA-25mm-r35j-6hgm](https://github.com/advisories/GHSA-25mm-r35j-6hgm), [GHSA-mhqm-9wj8-w7r4](https://github.com/advisories/GHSA-mhqm-9wj8-w7r4) and others fixed in 8.0.0 | High / Moderate | `nuxt > nitropack > @vercel/nft > @mapbox/node-pre-gyp` |
| `@nuxtjs/mdc` (`site/`) | `>=0.22.1` (for <0.22.1) | [GHSA-mxm6-v9r6-r94c](https://github.com/advisories/GHSA-mxm6-v9r6-r94c) | High | `@nuxt/content > @nuxtjs/mdc` |
| `brace-expansion` (`site/`) | `>=2.0.3` (for >=2.0.0 <2.0.3) / `>=5.0.9` (for >=5.0.0 <5.0.9) | [GHSA-jxxr-4gwj-5jf2](https://github.com/advisories/GHSA-jxxr-4gwj-5jf2), [GHSA-f886-m6hf-6m8v](https://github.com/advisories/GHSA-f886-m6hf-6m8v) | Moderate / High | `@nuxt/content > minimatch > brace-expansion` |
| `devalue` (`site/`) | `>=5.6.4` (for <=5.6.3) | [GHSA-cfw5-2vxh-hr84](https://github.com/advisories/GHSA-cfw5-2vxh-hr84), [GHSA-9rgm-9g3h-6x36](https://github.com/advisories/GHSA-9rgm-9g3h-6x36) | High / Moderate | `nuxt` |
| `esbuild` (`site/`) | `>=0.28.1` (for >=0.27.3 <0.28.1) | [GHSA-g7r4-m6w7-qqqr](https://github.com/advisories/GHSA-g7r4-m6w7-qqqr) | High | `vite` / `nuxt` |
| `glob` (`site/`) | `^15.0.5` (for >=11.0.0 <15.0.5) | [GHSA-ph72-6qx5-m2gq](https://github.com/advisories/GHSA-ph72-6qx5-m2gq) | Moderate | `nuxt > nitropack > @vercel/nft` |
| `h3` (`site/`) | `>=1.15.9` (for <1.15.9) | [GHSA-22cc-p3c6-wpvm](https://github.com/advisories/GHSA-22cc-p3c6-wpvm), [GHSA-wr4h-v87w-p3r7](https://github.com/advisories/GHSA-wr4h-v87w-p3r7), [GHSA-72gr-qfp7-vwhw](https://github.com/advisories/GHSA-72gr-qfp7-vwhw), [GHSA-4hxc-9384-m385](https://github.com/advisories/GHSA-4hxc-9384-m385) | High / Moderate | `nuxt > nitropack > h3` |
| `js-yaml` (`site/`) | `5.4.2` (for >=5.0.0) / `4.3.3` (for >=4.0.0 <5.0.0) | [GHSA-52cp-r559-cp3m](https://github.com/advisories/GHSA-52cp-r559-cp3m), [GHSA-5p4m-2wfm-xmqj](https://github.com/advisories/GHSA-5p4m-2wfm-xmqj), [GHSA-2xrw-5p2q-h55j](https://github.com/advisories/GHSA-2xrw-5p2q-h55j) | High | `gray-matter`, `@nuxt/eslint` |
| `katex` (`site/`) | `>=0.18.2` (for >=0.11.0 <0.18.2) | [GHSA-238p-pmpm-9mq7](https://github.com/advisories/GHSA-238p-pmpm-9mq7) | Low | `mermaid > katex` |
| `lodash-es` (`site/`) | `>=4.18.0` (for <4.18.0) | [GHSA-r5fr-rjxr-66jc](https://github.com/advisories/GHSA-r5fr-rjxr-66jc), [GHSA-f23m-r3pf-42rh](https://github.com/advisories/GHSA-f23m-r3pf-42rh) | High / Moderate | `mermaid > dagre-d3-es` (ESM variant of lodash) |
| `minimatch` (`site/`) | `^11.0.8` (for >=10.0.0 <11.0.8) | [GHSA-g3hv-75wg-m249](https://github.com/advisories/GHSA-g3hv-75wg-m249), [GHSA-c859-jr93-m5j4](https://github.com/advisories/GHSA-c859-jr93-m5j4), [GHSA-hqmv-qgp3-jx75](https://github.com/advisories/GHSA-hqmv-qgp3-jx75) | Moderate / Medium | `@nuxt/content > minimatch`, `glob > minimatch` |
| `node-forge` (`site/`) | `>=1.4.0` (for <1.4.0) | [CVE-2026-33891](https://www.cve.org/CVERecord?id=CVE-2026-33891), [CVE-2026-33894](https://www.cve.org/CVERecord?id=CVE-2026-33894), [CVE-2026-33895](https://www.cve.org/CVERecord?id=CVE-2026-33895), [CVE-2026-33896](https://www.cve.org/CVERecord?id=CVE-2026-33896) | High | `nuxt > @nuxt/cli > listhen > node-forge` |
| `picomatch` (`site/`) | `2.3.2` (for <2.3.2) / `4.0.4` (for >=4.0.0 <4.0.4) | [GHSA-c2c7-rcm5-vvqj](https://github.com/advisories/GHSA-c2c7-rcm5-vvqj), [GHSA-3v7f-55p6-f55p](https://github.com/advisories/GHSA-3v7f-55p6-f55p) | High / Moderate | `nuxt > unstorage > anymatch`, `nitropack > listhen > @parcel/watcher` |
| `postcss` (`site/`) | `>=8.5.10` (for <8.5.10) | [GHSA-qx2v-qp2m-jg93](https://github.com/advisories/GHSA-qx2v-qp2m-jg93) | Moderate | `nuxt > @nuxt/vite-builder > postcss` |
| `socket.io-parser` (`site/`) | `>=4.2.7` (for >=4.0.0 <4.2.7) | [GHSA-677m-j7p3-52f9](https://github.com/advisories/GHSA-677m-j7p3-52f9), [GHSA-2m8v-j782-fhvr](https://github.com/advisories/GHSA-2m8v-j782-fhvr) | High | `@nuxt/content > socket.io-client > socket.io-parser` |
| `srvx` (`site/`) | `>=0.11.13` (for <0.11.13) | [GHSA-p36q-q72m-gchr](https://github.com/advisories/GHSA-p36q-q72m-gchr) | Moderate | `nuxt > nitropack > srvx` |
| `svgo` (`site/`) | `>=4.0.1` (for 4.0.0) | [GHSA-xpqw-6gx7-v673](https://github.com/advisories/GHSA-xpqw-6gx7-v673), [GHSA-2p49-hgcm-8545](https://github.com/advisories/GHSA-2p49-hgcm-8545), [GHSA-w27v-7q3p-w38r](https://github.com/advisories/GHSA-w27v-7q3p-w38r) | High | `nuxt > @nuxt/vite-builder > cssnano > postcss-svgo` |
| `tar` (`site/`) | `>=7.5.11` (for <=7.5.10) | [GHSA-9ppj-qmqm-q256](https://github.com/advisories/GHSA-9ppj-qmqm-q256), [GHSA-23hp-3jrh-7fpw](https://github.com/advisories/GHSA-23hp-3jrh-7fpw) | Critical / High | `nuxt > nitropack > @vercel/nft > @mapbox/node-pre-gyp` |
| `ws` (`site/`) | `>=8.20.1` (for >=8.0.0 <8.20.1) | [GHSA-58qx-3vcg-4xpx](https://github.com/advisories/GHSA-58qx-3vcg-4xpx) | Moderate | `@nuxt/content > socket.io-client > engine.io-client > ws` |
| `yaml` (`site/`) | `>=2.8.3` (for >=2.0.0 <2.8.3) | [GHSA-48c2-rrv3-qjmp](https://github.com/advisories/GHSA-48c2-rrv3-qjmp) | Moderate | `@nuxt/eslint > @nuxt/devtools-kit > vite > yaml` |
| `zod` (`site/`) | `>=4.6.6` (for <4.6.6) | [GHSA-mrhx-c7xc-m3w5](https://github.com/advisories/GHSA-mrhx-c7xc-m3w5) | High | `@nuxt/content`, `@nuxt/ui`, `@nuxtjs/sitemap` |

**When to remove overrides:** After upstream packages release versions that natively depend on the patched versions, `pnpm audit` will pass without overrides. At that point, remove the override entries and verify. Overrides that remain after upstream updates are harmless (they match or are lower than the naturally resolved version) but should be cleaned up for hygiene.

**When adding new overrides:** Add the override to the relevant manifest (`frontend/package.json` and/or `site/package.json`, depending on which workspace's lockfile reports the advisory), update this table, and include the advisory URL in the commit message. Run `pnpm install` in that workspace to regenerate the lockfile and `pnpm audit` to verify.

### Gosec G117 — JSON Secret Field Policy

Gosec rule [G117](https://securego.io/docs/rules/g117.html) flags exported struct fields whose JSON key names match secret patterns (`password`, `apiKey`, `token`, `secret`). The rule aims to prevent accidental serialization of sensitive data — for example, a secret leaking into logs when a struct is formatted with `%+v` or marshaled to JSON in an error response.

**How Capacitarr handles this:**

1. **All internal structs use `json:"-"` tags on secret fields.** This includes:
   - `config.Config.JWTSecret` — application configuration
   - `db.AuthConfig.Password` and `db.AuthConfig.APIKey` — user credentials
   - All integration client structs (`EmbyClient.APIKey`, `PlexClient.Token`, etc.)

   These fields are **never** serialized to JSON. The `json:"-"` tag is the correct structural fix for G117 and prevents accidental exposure regardless of how the struct is used.

2. **Three files are excluded from G117 via per-file linter exclusion.** These files define structs where secret-pattern JSON keys are part of the REST API contract:
   - `internal/db/models.go` — `IntegrationConfig.APIKey` (`json:"apiKey"`) is the user-configured integration credential. It is **masked** before inclusion in any API response; only the last 4 characters are visible.
   - `routes/auth.go` — `LoginRequest.Password` (`json:"password"`) accepts the user's password for authentication. This struct is decode-only and is never JSON-encoded.
   - `routes/integrations.go` — Connection test request accepts an API key. Decode-only, never JSON-encoded.

   These exclusions are defined in `backend/.golangci.yml` using path+text matching. G117 remains **active for all other files** — any new struct with a secret-pattern JSON key will be flagged and must be addressed with either a `json:"-"` tag or an explicit addition to the exclusion list after security review.

**Why not a global G117 exclusion?** A global exclusion would silently pass any future struct that accidentally exposes a secret field in JSON. The per-file approach ensures that each exemption is explicitly documented and the rest of the codebase remains protected.

### Container Hardening

The official Docker image uses a hardened Alpine runtime:

- **Alpine digest pinned:** The runtime base image is pinned to a specific SHA-256 digest for reproducible, auditable builds. The digest is updated periodically (or via Renovate Bot) to pick up security patches
- **Package manager removed:** `apk` is deleted after installing runtime dependencies (`ca-certificates`, `tzdata`, `su-exec`). An attacker with code execution cannot install additional tools
- **No curl/wget packages:** Healthchecks use busybox `wget` (built into Alpine's busybox), eliminating the `curl` package from the attack surface
- **Capabilities dropped:** `cap_drop: ALL` removes all Linux capabilities, then `cap_add` restores only the 4 needed by the PUID/PGID entrypoint: `CHOWN` (chown /config), `DAC_OVERRIDE` (create user in /etc/passwd), `SETUID`/`SETGID` (su-exec drops to PUID:PGID). The Go binary itself needs zero capabilities
- **No privilege escalation:** `no-new-privileges: true` prevents any child process from gaining privileges via setuid/setgid binaries
- **Non-root execution:** The `entrypoint.sh` creates a user with the configured PUID/PGID and uses `su-exec` to drop from root to that user before starting the application

**Optional additional hardening** for advanced users:

```yaml
# Add to your docker-compose.yml for maximum lockdown:
services:
  capacitarr:
    read_only: true        # Immutable root filesystem
    tmpfs:
      - /tmp:size=10M      # Writable temp directory in RAM
    user: "1001:1001"      # Fixed UID/GID (replaces PUID/PGID env vars)
```

> **Note:** `read_only: true` requires using `user:` instead of `PUID/PGID` because the PUID/PGID entrypoint writes to `/etc/passwd` at startup. The `/config` volume is always writable regardless of `read_only`.

### Supply Chain Security — Docker Image Pinning

All Docker images used in CI pipelines and local `Makefile` targets are **pinned to specific version tags** rather than `:latest`. This prevents silent supply chain attacks where a compromised upstream image could propagate into our build and security scanning pipeline.

#### Pinning Policy

- **No `:latest` tags:** Every Docker image reference in CI workflows and `Makefile` must use a specific version tag (e.g., `:0.69.3`, `:v2.11.4`, `:3.21`)
- **No curl-pipe-to-shell:** CI jobs must not download and execute scripts from external URLs at runtime. All tools must be consumed via their official Docker images
- **Makefile ↔ CI parity:** Every tool version in CI workflows must match the corresponding version in the `Makefile`. Both files are updated together. Note: CI uses GitHub Actions (which install tool binaries directly), while the Makefile uses Docker images. Tool versions are kept in sync even though the delivery mechanism differs
- **Digest pinning for runtime image:** The production Dockerfile runtime base image (`alpine`) is pinned to a specific SHA-256 digest for reproducible, auditable builds

#### Regular Re-evaluation

Pinned Docker image versions are **re-evaluated on a regular basis** to pick up security patches and new features:

1. Check each pinned image for newer stable releases
2. Pull and test updated versions locally with `make ci`
3. Update version tags in both `Makefile` and CI workflows
4. Update the Dockerfile runtime base image digest if a new Alpine patch is available
5. Commit with `chore(deps): bump <tool> to v<version>`

#### Currently Pinned Images

| Image | Pinned Version | Purpose |
|-------|---------------|---------|
| `ghcr.io/aquasecurity/trivy` | `0.69.3` | Filesystem and container image vulnerability scanning |
| `golangci/golangci-lint` | `v2.11.4` | Go static analysis and linting |
| `zricethezav/gitleaks` | `v8.30.1` | Secret scanning in git history |
| `semgrep/semgrep` | `1.155.0` | Multi-language SAST scanning |
| `goreleaser/goreleaser-action@v6` | `version: v2.14.1` | Cross-compiled release binary builds (consumed via GitHub Action, not Docker image) |
| `google/go-containerregistry` (crane) | `v0.21.3` | Docker image mirroring (GHCR → Docker Hub) |
| `ghcr.io/zaproxy/zaproxy` | `stable` | OWASP ZAP DAST scanning (see note below) |
| `alpine` | `3.21` | Production runtime base image (digest-pinned in Dockerfile) |
| `node` | `24-alpine` | Frontend build and test |
| `golang` | `1.26.12-alpine` | Backend build and `govulncheck` |
| `golang` | `1.26.12` | Backend tests (Debian-based: `go test -race` needs a C compiler, which the Alpine image lacks) |
| `pnpm` (CLI) | `10.32.1` | Node.js package manager (pinned in Makefile and Dockerfile) |

> **Note on ZAP `:stable` tag:** The OWASP ZAP proxy image (`ghcr.io/zaproxy/zaproxy`) uses the `:stable` tag because ZAP does not publish individually versioned image tags. The `:stable` tag tracks the latest stable release. This is an accepted exception to the pinning policy — ZAP is used only for local DAST scanning (`make security:zap`), not in CI pipelines, so a compromised image cannot affect builds or releases.

> **Note on `crane`:** The `crane` CLI tool (from `google/go-containerregistry`) is used in the release pipeline to mirror multi-arch Docker images from GHCR to Docker Hub. It is currently installed via curl-pipe-to-shell in the GitHub Actions workflow (`release.yml`), which is a known deviation from the "no curl-pipe-to-shell" policy. This is being tracked for remediation (e.g., switching to a pre-built Docker image or a pinned GitHub Action).

**Next reassessment date:** 2026-06-28

### Important Caveats

- **Single-user design:** Capacitarr does not implement role-based access control. Anyone who signs in has full access
- **Local network assumption:** The security model assumes the application runs on a trusted local network or behind a reverse proxy
