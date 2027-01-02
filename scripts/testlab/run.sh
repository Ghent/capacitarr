#!/usr/bin/env bash
# Manages the test lab. See docs/development.md.
# Usage: run.sh up|reset|down|logs|scenarios|record
set -euo pipefail
cd "$(dirname "$0")"

export SCENARIO=${SCENARIO:-shared-disk} LAB_PORT=${LAB_PORT:-2188}
mode=${MODE:-approval}

# Both containers are always replaced together: their state is only in memory and
# has to match.
start() {
	docker compose up -d --force-recreate "$@"
	docker compose run --rm --no-deps -T lab seed -scenario "$SCENARIO" -mode "$mode"
	echo "Open http://localhost:$LAB_PORT"
}

case "${1:-}" in
up) start --build ;;
reset) start ;;
down) docker compose down --remove-orphans ;;
logs) docker compose logs -f lab ;;
scenarios)
	docker compose build -q lab
	docker compose run --rm --no-deps -T lab scenarios
	;;
record)
	: "${APP:?Set APP to radarr, sonarr, or plex}"
	: "${RECORD_URL:?Set RECORD_URL to the address of the app}"
	: "${RECORD_KEY:?Set RECORD_KEY to its API key or Plex token}"
	file=../../backend/internal/testlab/apishape/recorded/$APP.json
	new=$(mktemp)
	trap 'rm -f "$new"' EXIT
	docker compose build -q lab
	# Outside the lab's network, which has no route to real apps.
	docker run --rm --network host -e RECORD_URL -e RECORD_KEY capacitarr-testlab-lab record -type "$APP" >"$new"
	cat "$new" >"$file"
	echo "Saved $(realpath --relative-to=../.. "$file"). Check that it has only field names and types before you commit it."
	;;
*)
	sed -n 's/^# Usage: /Usage: /p' "$0" >&2
	exit 2
	;;
esac
