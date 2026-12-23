# Running an OWASP ZAP Scan

ZAP scans run locally. They are not part of CI. See the testing cadence in
`SECURITY.md` for when to run one.

`make security:zap` builds the current checkout and scans it in a throwaway
stack with an empty in-memory database and no route to the internet or your LAN.
It does not need or touch a running instance.

1. Create a branch named `chore/owasp-zap-scan-YYYYMMDD`.
2. Run `make security:zap`. Reports, the app log, and the scan log are written to `zap-out/`, which is gitignored.
3. Check the coverage summary at the end first. If it reports a coverage failure, fix the scan before reading ZAP's results.
4. Investigate every WARN and FAIL. Fix the cause, or record why it is a false positive.
5. Record the results in `docs/security/zap-baseline-YYYYMMDD.md`, using the most recent baseline as the template. Include the coverage summary and a comparison with the previous baseline. Do not commit the raw reports.
6. Update the DAST section of `SECURITY.md`: the latest baseline line, any changed counts, the breakdown link, and the list of previous baselines.
7. Run `make ci`, then commit as `docs(security): ...`.

## How the scan works

ZAP attacks a request by changing one value at a time, so it needs a valid
request to start from. The files in `scripts/zap/` provide that:

| File | Purpose |
|------|---------|
| `compose.yml` | The isolated app, a fake Radarr, and ZAP. |
| `hook.py` | Checks that protected operations reject anonymous requests, logs in, seeds data, and sends one valid request per operation through ZAP. Also relays each connection from its own loopback address, so rate limits do not block the scan. |
| `client.js` | Asks for a new connection per request, and tags attack requests in the app log. |
| `rules.tsv` | Known false positives, limited to the URLs where they occur. |
| `check_coverage.py` | Fails the run on missed operations, a lost session, malformed SQL, server errors, or panics, using the app's own log. |

When you add an API operation, document it in the OpenAPI spec and add a valid
request for it to `seed()` in `hook.py`. The coverage check fails until you do,
except for reads without path parameters, which are requested automatically.

## Limits

- A PASS means that ZAP found nothing, not that a class of bug is absent.
- `/events` never completes, so only its authentication is checked.
- Logout and the requests that wipe data run once and are not attacked. They take no input.
- Username and password changes are attacked with a wrong current password. A valid one would end the session and stop the scan.
- Rate limits are deliberately avoided here. Unit tests cover them.

## Expected exceptions

`rules.tsv` lists these. Investigate any other warning.

- Unexpected Content-Type (100001) outside `/api/v1/`: unknown routes return the embedded SPA as `text/html`.
- Timestamp Disclosure (10096) on worker stats and the forecast: both return plain numbers and run times by design.
