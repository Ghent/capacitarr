# Contributing to Capacitarr

Thank you for your interest in contributing to Capacitarr! This document outlines the process for contributing and the legal requirements.

## Contributor License Agreement (CLA)

By submitting a pull request or otherwise contributing to this project, you agree to the following terms:

1. **License Grant**: You grant Starshadow Studios a perpetual, worldwide, non-exclusive, royalty-free, irrevocable license to use, reproduce, modify, distribute, and sublicense your contributions under any license terms, including the PolyForm Noncommercial 1.0.0 license or any successor license chosen by the project maintainers.

2. **Original Work**: You represent that your contribution is your original work and that you have the legal right to grant this license. If your employer has rights to intellectual property that you create, you represent that you have received permission to make contributions on behalf of that employer.

3. **No Warranty**: You provide your contributions on an "as is" basis, without warranties or conditions of any kind.

4. **Acknowledgment**: You acknowledge that this project is licensed under the [PolyForm Noncommercial 1.0.0](LICENSE) license and that your contributions will be subject to the same license terms.

## How to Contribute

### Reporting Issues

- Use the project's issue tracker to report bugs or request features
- Include as much detail as possible: steps to reproduce, expected behavior, actual behavior, environment details

### Submitting Changes

1. Fork the repository
2. Create a branch from `main` following branch naming conventions. For work that belongs to a milestone branch, see [Milestone Branches](#milestone-branches):
   - `feature/` — New features
   - `fix/` — Bug fixes
   - `refactor/` — Code refactoring
   - `docs/` — Documentation changes
   - `test/` — Test improvements
   - `chore/` — Maintenance tasks
3. Make your changes following the project's coding standards
4. Write clear, atomic commits using [Conventional Commits](https://www.conventionalcommits.org/) format:
   ```
   feat(component): add new feature
   fix(api): resolve connection timeout
   docs: update installation guide
   ```
5. Ensure all tests pass
6. Submit a pull request with a clear description of your changes

### Milestone Branches

Work for a major release is collected on a milestone branch, such as `milestone/5.0`, while `main` stays ready for fixes to the current version. Only maintainers create milestone branches.

- **Pull requests:** create your branch from the milestone branch, and open the pull request against it. CI runs the same checks as for `main`.
- **Commits:** make one commit for each change that makes sense alone. The tests must pass at every commit, and each one keeps its own message in the history.
- **Changelog:** give a change that users notice its own `feat` or `fix` commit. Mark breaking changes with `!`, as in `feat(api)!: remove the old approval calls`. They always appear in the changelog.
- **Mistakes made on the milestone branch:** do not use `fix`, because users never had them. Correct the original commit before its pull request is merged, or use `refactor` afterwards.
- **Updates from `main`:** merge `main` into the milestone branch regularly. Never rebase the milestone branch.
- **Final merge:** merge the milestone branch into `main` with "Create a merge commit". Squashing would reduce the changelog to one line, and rebasing would change every commit.
- **Issues:** GitHub closes an issue when the commit with `Closes #N` reaches `main`. Until then, the checklist in the issue shows the progress.

### Architecture

Capacitarr uses a layered architecture with clear separation of concerns:

- **HTTP Layer** — Thin route handlers that parse requests, call services, and return responses
- **Service Layer** — All business logic lives in `backend/internal/services/`. Each service receives a `*gorm.DB` and `*events.EventBus` via constructor injection — no global state
- **Integration Layer** — Capability-based interfaces (`CollectionDataProvider`, `CollectionNameFetcher`, `CollectionResolver`, `Connectable`, `DiskReporter`, `LabelDataProvider`, `LabelManager`, `LabelNameFetcher`, `MediaDeleter`, `MediaSource`, `PosterManager`, `RequestProvider`, `RuleValueFetcher`, `WatchDataProvider`, `WatchlistProvider`). The `IntegrationRegistry` provides runtime capability discovery.
- **Enrichment Pipeline** — Composable enrichers auto-discovered from registry capabilities (watch data, requests, watchlists, collections, cross-references)
- **Scoring Engine** — Pluggable `ScoringFactor` interface for each scoring dimension. New factors can be added without modifying the evaluator. `engine.Evaluate` is pure (no DB, no queues).
- **Orchestrator** — Named product loop in `internal/orchestrator`: threshold → score → filter → expand collections → dispatch by mode. Depends on small interfaces (approval, deletion, sunset, integration config, event publisher), not `*services.Registry`. The poller is the clock and I/O shell.
- **Event Bus** — A typed pub/sub system with fan-out to three subscribers: activity persister (dashboard feed), notification dispatcher (Discord/Apprise), and SSE broadcaster (real-time browser updates)
- **Data Layer** — SQLite via GORM with SQL migrations

For the full architecture documentation with diagrams, see [docs/reference/architecture.md](docs/reference/architecture.md).

### Plans

Large or multi-session work is planned in a GitHub issue. Product code and published docs should state still-true constraints directly.

### GitHub Issues Workflow

Every issue has a type and a priority. Maintainers set both, so you do not need to choose them when you open an issue.

**Type** says what kind of work it is. Do not add a label that says the same thing.

| Type | Use for |
|---|---|
| Bug | Something does not work as it should |
| Feature | Something new that users can notice |
| Refactor | A change to how something that already exists is built or works, including redesigns |
| Task | Other work, such as tooling, tests, or docs |
| Support | A question or a request for help |

**Priority** says how much the issue affects users.

| Priority | Use for |
|---|---|
| Urgent | Media is deleted against the user's settings, or deletion is broken for a whole setup |
| High | The wrong media or too much media is deleted, engine runs are blocked, or a fix for one of these depends on the issue |
| Medium | Wrong or misleading behavior that does not delete media, and larger improvements |
| Low | Cleanup, convenience, and niche features |

When creating or updating an issue:

1. Set the type and the priority if they are missing. Change them only if the update makes them wrong.
2. Explain the priority in a `## Priority` section, after `## Goal` or at the end if there is no goal. Name the effect on users, how likely it is, a workaround, or the issue that depends on it. Leave the rest of the description as it is if someone else wrote it.

   ```markdown
   ## Priority

   **High.** One or two sentences that explain why.
   ```

3. When the priority changes, update the field and the section together.
4. Add the `response-needed` label if the issue needs more information.

To set both from the command line, replace `<N>` with the issue number. The `--type` option needs [GitHub CLI](https://cli.github.com/) 2.94.0 or later. Priority is an issue field, not a label, and `gh issue` has no option for it, so it is set through the API:

```bash
gh issue edit <N> --type Bug

# 52257839 is the ID of the Priority field. Use POST: PUT replaces all field values.
echo '{"issue_field_values":[{"field_id":52257839,"value":"High"}]}' |
  gh api -X POST 'repos/{owner}/{repo}/issues/<N>/issue-field-values' --input -
```

### Code Standards

- **Go backend**: Follow `gofmt` formatting; `golangci-lint` is run automatically via Docker
- **Vue frontend**: Follow the project's ESLint and Prettier configuration; use shadcn-vue components (not raw HTML elements); use ECharts via the dashboard/history components (`useEngineHistory`, `EngineActivityCard`)
- **Commits**: Use Conventional Commits format (required for changelog generation)
- **Documentation**: Update relevant docs when changing user-facing behavior
- **Services**: New business logic must be added to the service layer, not inline in route handlers. All DB access — both reads and writes — must go through services.
- **Integrations**: New integration clients must implement capability interfaces (not a monolithic interface)
- **Events**: All user-visible actions should publish typed events to the event bus

### Local Development Checks

Run the full CI pipeline locally before pushing:

```bash
make ci
```

This runs lint, test, and security checks using the **same Docker images** as the GitHub Actions CI pipeline. No additional tool installation required beyond Docker and pnpm.

Individual stages can be run separately:

```bash
make lint:ci       # golangci-lint + ESLint + Prettier format check + TypeScript typecheck
make test:ci       # go test + vitest
make security:ci   # govulncheck + pnpm audit + trivy + gitleaks + semgrep
```

For auto-fixing lint and formatting issues during development:

```bash
make lint          # ESLint --fix + golangci-lint (via Docker)
make format        # Prettier --write + gofmt
```

**Full build verification via Docker:**

```bash
docker compose up --build
```

> **Note:** Do not run the backend or frontend directly for testing. Use Docker Compose to ensure the build matches the production environment.

**Recommended workflow:**

```
make lint format → make ci → commit → push
     (fix)         (verify)
```

### Docker Image Pinning

All Docker images in the `Makefile` and CI workflows are pinned to specific version tags (no `:latest`). This protects against supply chain attacks where a compromised upstream image could silently enter our pipeline.

**When updating pinned versions:**

1. Pull the new image version locally
2. Run `make ci` to verify compatibility
3. Update the version tag in **both** `Makefile` and CI workflows — they must always match
4. Update the pinned versions table in `SECURITY.md`
5. Commit with `chore(deps): bump <tool> to v<version>`

**Never re-introduce `:latest` tags** or curl-pipe-to-shell install patterns in CI jobs.

### CI/CD Pipeline

Every push and pull request triggers a GitHub Actions CI pipeline with these stages:

1. **Lint** — `golangci-lint` (Go), ESLint + Prettier format check + TypeScript typecheck (frontend)
2. **Test** — `go test` and Vitest for the frontend
3. **Build** — Docker image build verification
4. **Security** — `govulncheck` (Go), `pnpm audit` (frontend), Trivy (filesystem vulnerability scan), Gitleaks (secret scanning), Semgrep (SAST)

The `make ci` command runs the same checks using the same Docker images, so if it passes locally it will pass in CI. Ensure all CI checks pass before requesting review.

### Pull Request Guidelines

- Keep PRs focused — one logical change per PR
- Include tests for new functionality where possible
- Update documentation if your change affects user-facing behavior
- Respond to review feedback promptly

## Questions?

If you have questions about contributing, open an issue.

## Support

Capacitarr is free and always will be. If it's useful to you, I'd love for you to donate to one of these animal rescue organizations:

- [UAnimals](https://uanimals.org/en/) — Rescuing and protecting animals in Ukraine
- [ASPCA](https://www.aspca.org/ways-to-help) — Preventing cruelty to animals in the US

You can also support the developer directly via [GitHub Sponsors](https://github.com/sponsors/ghent), [Ko-fi](https://ko-fi.com/ghent), or [Buy Me a Coffee](https://buymeacoffee.com/ghentgames).
