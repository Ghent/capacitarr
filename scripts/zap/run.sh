#!/usr/bin/env bash
# Scans a throwaway build of the current checkout. See docs/security/zap-scan.md.
set -euo pipefail
cd "$(dirname "$0")/../.."

out=zap-out
compose() { docker compose -f scripts/zap/compose.yml --profile scan "$@"; }
trap 'compose down --remove-orphans >/dev/null 2>&1' EXIT

COMMIT_SHA=$(git rev-parse --short HEAD)
export COMMIT_SHA
mkdir -p "$out"
rm -f "${out:?}"/{zap-report.html,zap-report.md,zap-report.json,openapi.yaml,rules.tsv,app.log,scan.log}
chmod 777 "$out" # ZAP runs as a different user

# ZAP only reads its inputs from this directory. hook.py rewrites the spec copy.
cp docs/reference/api/openapi.yaml scripts/zap/rules.tsv "$out/"
chmod 666 "$out/openapi.yaml"

compose down --remove-orphans >/dev/null 2>&1 || true
compose build --pull
compose up -d --wait app radarr

# ZAP detects blind injection by comparing repeated responses. With more than one
# thread, other attacks change the data in between and cause false positives.
scan=0
compose run --rm --no-deps -T zap zap-api-scan.py -t openapi.yaml -f openapi \
	--hook=/scan/hook.py -c rules.tsv \
	-r zap-report.html -w zap-report.md -J zap-report.json \
	-z "-config rules.cookie.ignorelist=jwt,authenticated -config scanner.threadPerHost=1" 2>&1 | tee "$out/scan.log" || scan=$?

compose logs --no-log-prefix --no-color app >"$out/app.log" 2>&1
coverage=0
compose run --rm --no-deps -T --entrypoint python3 zap \
	/scan/check_coverage.py /scan-spec/openapi.yaml /zap/wrk/app.log || coverage=$?

echo
echo "ZAP exit: $scan (0 = no findings), coverage exit: $coverage. Reports are in $out/."
[ "$scan" -eq 0 ] && [ "$coverage" -eq 0 ]
