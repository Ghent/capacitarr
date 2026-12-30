#!/usr/bin/env bash
# Print the GitHub release page text for a tag, taken from CHANGELOG.md.
#
#   scripts/release-notes.sh v4.1.0
#
# A section with highlights is published without its commit list, which readers
# can open through the link at the end. Without highlights, as in a release
# candidate, the whole section is published.
set -euo pipefail

tag=${1:?usage: scripts/release-notes.sh TAG}
cd "$(dirname "$0")/.."

section=$(awk -v heading="## [${tag#v}]" '
  index($0, "## [") == 1 { found = index($0, heading) == 1 }
  found
' CHANGELOG.md)
if [[ -z $section ]]; then
  echo "CHANGELOG.md has no section for $tag" >&2
  exit 1
fi

if grep -q '^## .*Highlights' <<<"$section"; then
  section=$(awk "/^## What's Changed/ { exit } { print }" <<<"$section")
fi

printf '%s\n\n**Full changelog:** https://github.com/Ghent/capacitarr/blob/%s/CHANGELOG.md\n' "$section" "$tag"
