"""zap-api-scan.py hooks that prepare the app so attacks get past validation.

ZAP attacks a request by changing one value at a time. Without a valid session,
real IDs, and valid bodies, nearly every attack is rejected before it reaches the
code under test. So this seeds data and sends one valid request per operation
through ZAP, which then uses those requests as the starting point for its attacks.
"""

import json
import random
import re
import socket
import socketserver
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from datetime import datetime, timedelta, timezone

import yaml

APP = ("127.0.0.1", 2187)
RELAY = ("127.0.0.1", 2188)
BASE = "http://localhost:2188/api/v1"
RADARR = "http://radarr:7878"
SPEC = "/scan-spec/openapi.yaml"
USER, PASSWORD = "zapadmin", "zap-scan-throwaway"

# Operations with no input to attack that would wipe the seeded data or end the
# session mid-scan.
NOT_ATTACKED = [
    ("POST", "/auth/logout"),
    ("DELETE", "/data/reset"),
    ("POST", "/approval-queue/clear"),
    ("POST", "/deletion-queue/clear"),
    ("POST", "/sunset-queue/clear"),
]
# ZAP sends each imported operation once. A stream never completes, so ZAP would
# wait for its timeout, and a logout would end the session that the scan uses.
NOT_IMPORTED = ["/events", "/auth/logout"]


class Relay(socketserver.BaseRequestHandler):
    """Passes a connection on to the app from a random loopback address.

    The app limits some requests per client address. Without this, the scan would
    use up those limits and the endpoints behind them would not be tested.
    """

    def handle(self):
        source = f"127.{random.randint(1, 254)}.{random.randint(0, 255)}.{random.randint(1, 254)}"
        with socket.create_connection(APP, source_address=(source, 0)) as app:
            back = threading.Thread(target=self.copy, args=(app, self.request), daemon=True)
            back.start()
            self.copy(self.request, app)
            back.join()

    @staticmethod
    def copy(src, dst):
        try:
            while data := src.recv(65536):
                dst.sendall(data)
            dst.shutdown(socket.SHUT_WR)
        except OSError:
            pass  # either side may drop the connection


class RelayServer(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True
    request_queue_size = 128


class Client:
    def __init__(self, proxy=None):
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({"http": proxy} if proxy else {}))
        self.token = None

    def send(self, method, path, body=None):
        """Returns (status, parsed JSON or None, headers)."""
        headers = {"Content-Type": "application/json"}
        if self.token:
            headers["Authorization"] = "Bearer " + self.token
        data = None if body is None else json.dumps(body).encode()
        req = urllib.request.Request(BASE + path, data, headers, method=method)
        try:
            with self.opener.open(req, timeout=60) as resp:
                status, raw, out = resp.status, resp.read(), resp.headers
        except urllib.error.HTTPError as err:
            status, raw, out = err.code, err.read(), err.headers
        try:
            return status, json.loads(raw), out
        except ValueError:
            return status, None, out

    def ok(self, method, path, body=None):
        status, data, headers = self.send(method, path, body)
        if not 200 <= status < 300:
            raise RuntimeError(f"seed request {method} {path} returned {status}: {data}")
        return data, headers

    def login(self, username, password):
        self.token = None
        _, headers = self.ok("POST", "/auth/login", {"username": username, "password": password})
        self.token = re.search(r"jwt=([^;]+)", " ".join(headers.get_all("Set-Cookie")))[1]


def wait_for(what, check, timeout=60):
    deadline = time.time() + timeout
    while time.time() < deadline:
        result = check()
        if result:
            return result
        time.sleep(1)
    raise RuntimeError("timed out waiting for " + what)


def check_auth_required(spec):
    """Every operation not marked public must reject an anonymous request."""
    anonymous, exposed = Client(), []
    for path, item in spec["paths"].items():
        for method, op in item.items():
            if method not in ("get", "post", "put", "patch", "delete") or op.get("security") == []:
                continue
            url = re.sub(r"\{.*?\}", "1", path)
            status, _, _ = anonymous.send(method.upper(), url, None if method in ("get", "delete") else {})
            if status != 401:
                exposed.append(f"{method.upper()} {path} returned {status}")
    if exposed:
        raise RuntimeError("operations reachable without authentication: " + "; ".join(exposed))
    print("Authentication check passed: every protected operation returned 401")


def seed(api):
    """Sends a valid request for every operation, creating the data they need."""
    api.ok("DELETE", "/data/reset")
    for queue in ("approval-queue", "deletion-queue", "sunset-queue"):
        api.ok("POST", f"/{queue}/clear")

    api.ok("POST", "/auth/logout")
    if api.send("GET", "/auth/apikey")[0] != 401:
        raise RuntimeError("a token still works after logout")
    api.login(USER, PASSWORD)

    # Credential changes end every session. The password change must come last: it
    # makes ZAP's variations of both requests carry an old password, so they are
    # rejected. Otherwise one would succeed and log the rest of the scan out.
    api.ok("PUT", "/auth/username", {"newUsername": USER + "2", "currentPassword": PASSWORD})
    api.login(USER + "2", PASSWORD)
    api.ok("PUT", "/auth/password", {"currentPassword": PASSWORD, "newPassword": PASSWORD + "-2"})
    api.login(USER + "2", PASSWORD + "-2")

    integration = {"type": "radarr", "name": "Radarr", "url": RADARR, "apiKey": "zap-scan-key"}
    main = api.ok("POST", "/integrations", integration)[0]["id"]
    spare = api.ok("POST", "/integrations", {**integration, "name": "Spare"})[0]["id"]
    api.ok("DELETE", f"/integrations/{spare}")
    api.ok("GET", f"/integrations/{main}")
    api.ok("PUT", f"/integrations/{main}", {**integration, "enabled": True})
    api.ok("POST", "/integrations/test", {k: integration[k] for k in ("type", "url", "apiKey")})

    api.ok("PATCH", "/preferences/engine", {
        "defaultDiskGroupMode": "approval", "tiebreakerMethod": "size_desc",
        "deletionsEnabled": False, "snoozeDurationHours": 24,
    })
    api.ok("PATCH", "/preferences/sunset", {
        "sunsetDays": 30, "sunsetLabel": "capacitarr-sunset", "posterOverlayStyle": "off",
        "sunsetRescoreEnabled": True, "savedDurationDays": 7, "savedLabel": "capacitarr-saved",
    })
    api.ok("PATCH", "/preferences/content", {"deadContentMinDays": 90, "staleContentDays": 180})
    api.ok("PATCH", "/preferences/advanced", {
        "logLevel": "info", "pollIntervalSeconds": 3600, "deletionQueueDelaySeconds": 300,
        "auditLogRetentionDays": 30, "checkForUpdates": False, "backupRetentionDays": 7,
        "sessionLifetimeDays": 1,
    })
    prefs = api.ok("GET", "/preferences")[0]
    api.ok("PUT", "/preferences", {k: v for k, v in prefs.items() if k not in ("updatedAt", "logLevelOverridden")})

    # The first run discovers the disks; the second fills both queues.
    api.ok("POST", "/engine/run")
    groups = wait_for("disk groups", lambda: (lambda g: g if len(g) == 2 else None)(api.ok("GET", "/disk-groups")[0]))
    for group in groups:
        update = {"thresholdPct": 85, "targetPct": 75, "mode": "approval"}
        if group["mountPath"] == "/sunset":
            update.update(mode="sunset", sunsetPct=60)
        api.ok("PUT", f"/disk-groups/{group['id']}", update)
        # Keeps every integration on its disk, because a change would empty the queues.
        disks = api.ok("GET", f"/disk-groups/{group['id']}/disks")[0]
        api.ok("PUT", f"/disk-groups/{group['id']}/disks", [
            {"integrationId": d["integrationId"], "diskNumber": d["diskNumber"] or 1} for d in disks])
        api.ok("POST", f"/disk-groups/{group['id']}/resume")

    def queues():
        api.ok("POST", "/engine/run")
        time.sleep(3)
        approval, sunset = (api.ok("GET", f"/{q}-queue")[0] for q in ("approval", "sunset"))
        return (approval, sunset) if len(approval) >= 7 and len(sunset) >= 2 else None

    approval, sunset = wait_for("approval and sunset items", queues)
    reject, dismiss, *approve = (item["id"] for item in approval[:6])
    for item in approve:
        api.ok("POST", f"/approval-queue/{item}/approve")
    api.ok("POST", f"/approval-queue/{reject}/reject")
    api.ok("POST", f"/approval-queue/{reject}/unsnooze")
    api.ok("DELETE", f"/approval-queue/{dismiss}")
    # Nothing is seeded with a collection, so 404 is the valid answer here.
    for action in ("approve", "reject"):
        api.send("POST", f"/approval-queue/group/{action}", {"collectionGroup": "Serenity Collection"})
    date = (datetime.now(timezone.utc) + timedelta(days=60)).strftime("%Y-%m-%d")
    api.ok("PATCH", f"/sunset-queue/{sunset[0]['id']}", {"deletionDate": date})
    api.ok("DELETE", f"/sunset-queue/{sunset[1]['id']}")
    for action in ("refresh-labels", "refresh-posters", "restore-posters"):
        api.ok("POST", f"/sunset-queue/{action}")

    api.ok("POST", "/delete", [{
        "mediaName": "Serenity 40", "mediaType": "movie", "integrationId": main, "externalId": "40",
        "sizeBytes": 1024, "scoreDetails": "[]", "posterUrl": "", "score": 0.5,
    }])
    queued = wait_for("approved items to be queued for deletion", lambda: (
        lambda q: q if len(q) >= 3 else None)(api.ok("GET", "/deletion-queue")[0]))
    identity = ("diskGroupId", "integrationId", "externalId")
    api.ok("POST", "/deletion-queue/snooze", {k: queued[0][k] for k in identity})
    api.ok("DELETE", "/deletion-queue?" + urllib.parse.urlencode({k: queued[1][k] for k in identity}))

    rule = {"integrationId": main, "field": "title", "operator": "contains", "value": "Serenity", "effect": "lean_keep", "enabled": True}
    rules = [api.ok("POST", "/custom-rules", {**rule, "value": f"Serenity {n}"})[0]["id"] for n in range(3)]
    api.ok("DELETE", f"/custom-rules/{rules[2]}")
    api.ok("PUT", f"/custom-rules/{rules[0]}", rule)
    api.ok("PUT", "/custom-rules/reorder", {"order": [rules[1], rules[0]]})
    api.ok("GET", f"/custom-rules/{rules[0]}/impact")
    api.ok("GET", f"/custom-rules/{rules[0]}/context")
    api.ok("GET", f"/rule-values?integration_id={main}&action=quality")
    api.ok("GET", "/rule-fields?service_type=radarr")

    channel = {"type": "discord", "name": "Discord", "webhookUrl": RADARR + "/webhook", "enabled": True}
    channels = [api.ok("POST", "/notifications/channels", channel)[0]["id"] for _ in range(2)]
    api.ok("PUT", f"/notifications/channels/{channels[0]}", channel)
    api.ok("POST", f"/notifications/channels/{channels[0]}/test")
    api.ok("DELETE", f"/notifications/channels/{channels[1]}")

    weights = api.ok("GET", "/scoring-factor-weights")[0]
    api.ok("PUT", "/scoring-factor-weights", {w["key"]: w["weight"] for w in weights})

    payload = api.ok("GET", "/settings/export")[0]
    sections = {k: True for k in ("preferences", "rules", "integrations", "diskGroups", "notificationChannels")}
    request = {"payload": payload, "sections": {**sections, "mode": "merge"}}
    api.ok("POST", "/settings/import/preview", request)
    api.ok("POST", "/settings/import", request)
    api.ok("POST", "/settings/import/commit", {**request, "overrides": []})

    api.ok("POST", "/auth/apikey")


def zap_started(zap, target):
    threading.Thread(target=RelayServer(RELAY, Relay).serve_forever, daemon=True).start()
    with open(SPEC) as f:
        spec = yaml.safe_load(f)
    check_auth_required(spec)

    zap.script.load("client", "httpsender", "Graal.js", "/scan/client.js")
    if zap.script.enable("client") != "OK":
        raise RuntimeError("could not enable client.js")
    api = Client(proxy=zap._ZAPv2__proxies["http"])
    api.login(USER, PASSWORD)
    seed(api)

    zap.replacer.add_rule("session", True, "REQ_HEADER", False, "Authorization", "Bearer " + api.token)
    for method, path in NOT_ATTACKED:
        zap.ascan.exclude_from_scan(re.escape(BASE + path) + ".*")

    # Send the parameterless reads too, so each starts from a known-good request.
    for path, item in spec["paths"].items():
        if "get" in item and "{" not in path and path not in NOT_IMPORTED:
            api.send("GET", path)

    spec["servers"] = [{"url": BASE}]
    for path in NOT_IMPORTED:
        del spec["paths"][path]
    with open("/zap/wrk/openapi.yaml", "w") as f:
        yaml.safe_dump(spec, f)
