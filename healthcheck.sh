#!/bin/sh
set -e

# Docker HEALTHCHECK processes inherit the container environment (BASE_URL, PORT),
# not variables exported later by entrypoint.sh. Probe the same prefixed health
# path the app serves.
PORT="${PORT:-2187}"
HEALTH_BASE="${BASE_URL:-/}"

case "$HEALTH_BASE" in
    /*) ;;
    *) HEALTH_BASE="/$HEALTH_BASE" ;;
esac
case "$HEALTH_BASE" in
    */) ;;
    *) HEALTH_BASE="$HEALTH_BASE/" ;;
esac

wget -qO /dev/null "http://localhost:${PORT}${HEALTH_BASE}api/v1/health"
