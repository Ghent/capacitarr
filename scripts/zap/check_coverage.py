"""Checks from the app's own log that the scan reached and attacked every operation.

ZAP reports PASS for a rule even when the requests never got past validation, and
folds thousands of server errors into one low-risk warning. This fails on both.

Usage: check_coverage.py <openapi.yaml> <app.log>
"""

import collections
import json
import re
import sys

import yaml

# Operations the scan cannot fully exercise, and why.
NO_VALID_REQUEST = {
    "POST /approval-queue/group/approve": "no collection is seeded",
    "POST /approval-queue/group/reject": "no collection is seeded",
    "GET /auth/oidc/login": "needs an OIDC provider",
    "GET /auth/oidc/callback": "needs an OIDC provider",
    "POST /migration/execute": "needs a 1.x database",
    "POST /migration/dismiss": "needs a 1.x database",
    "GET /events": "never completes; only its authentication is checked",
}
NOT_ATTACKED = {
    "GET /events": "never completes",
    "POST /auth/logout": "no input, ends the session",
    "DELETE /data/reset": "no input, wipes seeded data",
    "POST /approval-queue/clear": "no input, wipes seeded data",
    "POST /deletion-queue/clear": "no input, wipes seeded data",
    "POST /sunset-queue/clear": "no input, wipes seeded data",
}

# These check a password, so a 401 does not mean that the session was lost.
CHECKS_PASSWORD = {"POST /auth/login", "PUT /auth/password", "PUT /auth/username"}

spec_path, log_path = sys.argv[1:]
with open(spec_path) as f:
    paths = yaml.safe_load(f)["paths"]
operations = [
    (f"{m.upper()} {p}", m.upper(), re.compile("/api/v1" + re.sub(r"\{.*?\}", "[^/]+", p) + "/?"))
    for p, item in paths.items()
    for m in item
    if m in ("get", "post", "put", "patch", "delete")
]
operations.sort(key=lambda o: o[0].count("{"))  # literal paths win over parameters

names = [n for n, _, _ in operations]

valid, attacked, reached = (collections.Counter() for _ in range(3))
errors, logged_out, bad_sql, panics = collections.Counter(), collections.Counter(), collections.Counter(), 0
# Input that breaks out of a query parameter nearly always causes one of these.
SQL_SYNTAX = re.compile(r"syntax error|unrecognized token|incomplete input|no such (column|table|function)")
with open(log_path) as f:
    for line in f:
        try:
            entry = json.loads(line)
        except ValueError:
            continue
        panics += "panic" in entry or "panic" in entry.get("msg", "").lower()
        if entry.get("msg") == "SQL error" and SQL_SYNTAX.search(entry.get("error", "")):
            bad_sql[entry["error"]] += 1
        if entry.get("msg") != "request":
            continue
        path, status = entry["uri"].split("?")[0], entry["status"]
        name = next((n for n, m, rx in operations if m == entry["method"] and rx.fullmatch(path)), None)
        if name is None:
            name = f"{entry['method']} (undocumented path)"
        ok = 200 <= status < 300
        valid[name] += ok
        if entry.get("requestId") == "zap-attack":
            attacked[name] += 1
            reached[name] += ok
            if status == 401 and name in names and name not in CHECKS_PASSWORD:
                logged_out[name] += 1
        # 502 means the fake upstream was replaced by an attack value.
        if status >= 500 and status != 502:
            errors[name] += 1

unreached = [n for n in names if not valid[n] and n not in NO_VALID_REQUEST]
unattacked = [n for n in names if not attacked[n] and n not in NOT_ATTACKED]

print(f"\nOperations in spec:            {len(names)}")
print(f"Answered a valid request:      {sum(1 for n in names if valid[n])}")
print(f"Attacked:                      {sum(1 for n in names if attacked[n])}")
print(f"Accepted at least one attack:  {sum(1 for n in names if reached[n])}")
print(f"Attack requests:               {sum(attacked.values())}")

failed = False
for title, items in (
    ("Never answered a valid request", unreached),
    ("Never attacked", unattacked),
    ("Attacks rejected as logged out", [f"{n}: {c}" for n, c in logged_out.most_common()]),
    ("Malformed SQL reached the database", [f"{e}: {c}" for e, c in bad_sql.most_common()]),
    ("Server errors (5xx)", [f"{n}: {c}" for n, c in errors.most_common()]),
    ("Panics", [str(panics)] if panics else []),
):
    if items:
        failed = True
        print(f"\nFAIL {title}:")
        for item in items:
            print("  " + item)
if not failed:
    print("\nPASS coverage and server error checks")
sys.exit(failed)
