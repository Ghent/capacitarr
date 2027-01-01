"""Minimal Radarr stand-in that gives the scanned app disk groups and queue items.

Any other request gets an empty 200, so it also serves as a webhook target.
"""

import json
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

GB = 1024**3
DISKS = ["/approval", "/sunset"]


def movie(n):
    return {
        "id": n,
        "title": f"Serenity {n}",
        "year": 2005,
        "tmdbId": 1000 + n,
        "path": f"{DISKS[n % 2]}/Serenity {n}",
        "monitored": True,
        "hasFile": True,
        "sizeOnDisk": 2 * GB,
        "originalLanguage": {"id": 1, "name": "English"},
        "genres": ["Science Fiction"],
        "tags": [1],
        "qualityProfileId": 1,
        "added": "2020-01-01T00:00:00Z",
    }


RESPONSES = {
    "/api/v3/system/status": {"version": "5.0.0"},
    "/api/v3/diskspace": [{"path": d, "totalSpace": 1000 * GB, "freeSpace": 50 * GB} for d in DISKS],
    "/api/v3/rootfolder": [{"path": d} for d in DISKS],
    # Without an answer, Capacitarr pauses the cleanup and the queues stay empty.
    "/api/v3/config/mediamanagement": {"recycleBin": ""},
    "/api/v3/qualityprofile": [{"id": 1, "name": "HD-1080p"}],
    "/api/v3/tag": [{"id": 1, "label": "serenity"}],
    "/api/v3/movie": [movie(n) for n in range(1, 41)],
}


class Handler(BaseHTTPRequestHandler):
    def reply(self):
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        body = json.dumps(RESPONSES.get(self.path.split("?")[0], {})).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    do_GET = do_POST = do_PUT = do_DELETE = reply

    def log_message(self, *_):
        pass


ThreadingHTTPServer(("", 7878), Handler).serve_forever()
