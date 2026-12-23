# Running an OWASP ZAP Scan

ZAP scans run locally against a running instance. They are not part of CI. See
the testing cadence in `SECURITY.md` for when to run one.

1. Create a branch named `chore/owasp-zap-scan-YYYYMMDD`.
2. Start the app with `make build`. Wait until `docker inspect` reports the container as `healthy`, or `http://localhost:2187/api/v1/health` responds successfully.
3. Run `make security:zap`. ZAP exits non-zero on any WARN, so judge the result by the FAIL, WARN, and PASS counts, not the exit code.
4. Stop the app with `make down`. Do not use `-v` or `make clean:all`, which delete the data volumes.
5. Record the results in `docs/security/zap-baseline-YYYYMMDD.md`, using the most recent baseline as the template. Include a comparison with the previous baseline. Do not commit the raw `zap-report.html` or `zap-report.md`; both are gitignored.
6. Update the DAST section of `SECURITY.md`: the latest baseline line, any changed counts, the breakdown link, and the list of previous baselines.
7. Run `make ci`, then commit as `docs(security): ...`.

## Expected warning

`Unexpected Content-Type` (rule 100001) is a known false positive. Unknown routes
return the embedded SPA as `text/html`. Real `/api/v1/` endpoints return
`application/json`. Investigate any other warning.
