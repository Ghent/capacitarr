#!/usr/bin/env bash
# Manages the test lab. See docs/development.md.
# Usage: run.sh up|reset|down|logs|scenarios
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
*)
	sed -n 's/^# Usage: /Usage: /p' "$0" >&2
	exit 2
	;;
esac
