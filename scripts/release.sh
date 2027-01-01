#!/usr/bin/env bash
# Prepare a release: write its CHANGELOG.md section and set the version.
#
#   scripts/release.sh       Stable release, with everything since the last stable one
#   scripts/release.sh rc    Release candidate, with everything since the last release
#
# It does not commit or tag. See docs/releasing.md for the steps that follow.
set -euo pipefail

die() {
  echo "release: $*" >&2
  exit 1
}

channel=${1:-stable}
[[ $# -le 1 && $channel =~ ^(stable|rc)$ ]] || die "usage: scripts/release.sh [rc]"

cd "$(git rev-parse --show-toplevel)"
[[ -z $(git status --porcelain --untracked-files=no) ]] || die "commit or stash your changes first"

# Newest first. The suffix setting sorts v1.0.0-rc.1 before v1.0.0.
tags=$(git -c versionsort.suffix=- tag --merged HEAD --list 'v[0-9]*' --sort=-version:refname)
last=$(head -n 1 <<<"$tags")
stable=$(grep -v -m 1 -e - <<<"$tags") || die "no stable version tag found"

# The version always counts from the last stable release, so that a breaking
# change in a release candidate still leads to a new major version.
next=$(git cliff "$stable..HEAD" --ignore-tags=- --bumped-version 2>/dev/null)
if [[ $channel == stable ]]; then
  from=$stable
else
  from=$last
  # Not only merged tags: a number that exists anywhere cannot be used again.
  candidate=$(git tag --list "$next-rc.*" | sed 's/.*-rc\.//' | sort -n | tail -n 1)
  next=$next-rc.$((${candidate:-0} + 1))
fi
version=${next#v}

grep -qF "## [$version]" CHANGELOG.md && die "CHANGELOG.md already has a section for $version"
section=$(git cliff "$from..HEAD" --ignore-tags=- --tag "$next" 2>/dev/null)
grep -q '^- ' <<<"$section" || die "nothing to release since $from"

# A random quote in small italics under the version heading. GitHub removes
# <small>, but keeps <sub>. The Discord message reads the quote from this line.
quote=$(shuf -n 1 scripts/release-quotes.txt)
section=$(awk -v quote="<sub>*$quote*</sub>" '{ print } NR == 1 { print ""; print quote }' <<<"$section")

# A stable section repeats the changes of its release candidates, so theirs go.
keep_from=1
if [[ $channel == stable ]]; then
  keep_from=$(grep -nF -m 1 "## [${stable#v}]" CHANGELOG.md | cut -d: -f1) ||
    die "CHANGELOG.md has no section for $stable"
fi
new=$(mktemp)
trap 'rm -f "$new"' EXIT
{
  printf '%s\n\n' "$section"
  tail -n "+$keep_from" CHANGELOG.md
} >"$new"
cat "$new" >CHANGELOG.md

for dir in . frontend; do
  (cd "$dir" && npm version "$version" --no-git-tag-version --allow-same-version >/dev/null)
done

echo "Prepared $next with the changes since $from. Nothing is committed or tagged."
if grep -qF '[**breaking**]' <<<"$section"; then
  echo "It has breaking changes: add upgrade notes at the top of its CHANGELOG.md section."
fi
echo "Next: review CHANGELOG.md and follow docs/releasing.md."
