# Plans

New plans are GitHub issues, not files in this directory. See "Issues and
plans" in [`AGENTS.md`](../../AGENTS.md).

`00-active/` holds older plan files that have not been moved yet. Do not add new
files here. A file being present does not mean the work is still open, so check
the code before relying on its status.

## Closing an existing plan file

1. Copy any still-true constraint into `docs/reference/`, `docs/development.md`, or a code comment. Do not leave the plan as the only home of a product invariant.
2. Mark its status, copy it to the matching category folder in the private archive, then delete it from this repo.

## Archive

Historical plans live in the private repo [Ghent/capacitarr-plans](https://github.com/Ghent/capacitarr-plans). That repo is **private, not a product, and not licensed for use**. The docs site does not publish this directory.

Do not edit archived plans to keep them current, and do not add finished plans back onto `main`.

## Marketing screenshots

New marketing shots are authored as WebP under `site/public/screenshots/`. Do not commit a root `screenshots/` PNG tree.
