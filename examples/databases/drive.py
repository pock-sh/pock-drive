"""A tiny client for the drive's database API (docs/databases.md).

Standard library only. Signs in through the local dev login (never use this
against a real drive), makes a personal API token, and calls the API with
it. Ports come from gerry, never hardcoded.
"""

import hashlib
import hmac
import http.server
import json
import queue
import subprocess
import threading
import urllib.error
import urllib.request


def gerry_port(owner):
    return subprocess.run(["gerry", "port", "--owner", owner, "-q"], check=True, capture_output=True, text=True).stdout.strip()


class DriveError(Exception):
    def __init__(self, status, body):
        self.status, self.body = status, body
        super().__init__(f"{status} {body.get('error')}: {body.get('message')}")

    @property
    def code(self):
        return self.body.get("error")


class Drive:
    def __init__(self, base, token=None, cookie=None):
        self.base, self.token, self.cookie = base.rstrip("/"), token, cookie

    def call(self, method, path, body=None):
        data = json.dumps(body).encode() if body is not None else None
        req = urllib.request.Request(self.base + path, data=data, method=method)
        req.add_header("Accept", "application/json")
        req.add_header("X-Drive-Request", "1")
        if data is not None:
            req.add_header("Content-Type", "application/json")
        if self.token:
            req.add_header("Authorization", "Bearer " + self.token)
        elif self.cookie:
            req.add_header("Cookie", self.cookie)
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                raw = r.read()
                self.last_headers = r.headers
                return json.loads(raw) if raw else None
        except urllib.error.HTTPError as e:
            raw = e.read()
            try:
                b = json.loads(raw)
            except ValueError:
                b = {"error": "http", "message": raw.decode(errors="replace")[:200]}
            raise DriveError(e.code, b) from None

    @classmethod
    def dev_login(cls, base, email, token_name):
        """Sign in as a dev fixture person and return a client using a fresh API token."""
        anon = cls(base)
        users = anon.call("GET", "/api/v1/dev/users")
        if isinstance(users, dict):
            users = users.get("items") or users.get("users") or []
        user = next(u for u in users if u.get("email") == email)
        req = urllib.request.Request(base.rstrip("/") + "/api/v1/dev/login", data=json.dumps({"user_id": user["id"]}).encode(), method="POST")
        req.add_header("Content-Type", "application/json")
        req.add_header("X-Drive-Request", "1")
        with urllib.request.urlopen(req, timeout=30) as r:
            me = json.loads(r.read())
            cookie = r.headers.get("Set-Cookie").split(";", 1)[0]
        session = cls(base, cookie=cookie)
        tok = session.call("POST", "/api/v1/tokens", {"name": token_name})
        d = cls(base, token=tok["token"])
        d.root_id, d.user = me["root_id"], me["user"]
        return d

    # ---- databases ----
    def mkdir(self, parent, name):
        return self.call("POST", f"/api/v1/nodes/{parent}/folders", {"name": name})["id"]

    def create_database(self, folder, name, schema_sql="", statements=(), editors_edit_rows=False):
        return self.call("POST", f"/api/v1/nodes/{folder}/databases",
                         {"name": name, "schema_sql": schema_sql, "statements": list(statements), "editors_edit_rows": editors_edit_rows})

    def info(self, db, version_id=None):
        return self.call("GET", f"/api/v1/nodes/{db}/database" + (f"?version_id={version_id}" if version_id else ""))

    def query(self, db, sql, params=None, version_id=None):
        return self.call("POST", f"/api/v1/nodes/{db}/database/query", {"sql": sql, "params": params or {}, "version_id": version_id})

    def run(self, db, operation_id, calls, base_version_id=None):
        """One transaction. calls: [(statement, params), ...], or call dicts
        ({"operation": name, "params": {...}}, {"name": ..., "param_sets": [...]})."""
        body = {"operation_id": operation_id, "statements": [c if isinstance(c, dict) else {"name": c[0], "params": c[1] or {}} for c in calls]}
        if base_version_id:
            body["base_version_id"] = base_version_id
        return self.call("POST", f"/api/v1/nodes/{db}/database/transactions", body)

    def set_statements(self, db, statements, operations=None):
        body = {"statements": list(statements)}
        if operations is not None:
            body["operations"] = list(operations)
        return self.call("PUT", f"/api/v1/nodes/{db}/database/statements", body)

    def download(self, node):
        """The file's current bytes (following the drive's redirect to storage
        without sending it the token)."""
        req = urllib.request.Request(self.base + f"/api/v1/nodes/{node}/download")
        if self.token:
            req.add_unredirected_header("Authorization", "Bearer " + self.token)
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.read()

    def changes(self, db, after=0, limit=100):
        return self.call("GET", f"/api/v1/nodes/{db}/database/changes?after={after}&limit={limit}")

    def webhook(self, folder, url, event_types=("database.committed",)):
        return self.call("POST", f"/api/v1/nodes/{folder}/webhooks", {"url": url, "event_types": list(event_types)})


class WebhookReceiver:
    """A one-file webhook receiver: checks the signature, queues the events."""

    def __init__(self, port):
        self.port, self.secret, self.events = int(port), None, queue.Queue()
        outer = self

        class H(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                body = self.rfile.read(int(self.headers.get("Content-Length", 0)))
                sig = self.headers.get("X-Drive-Signature", "")
                ok = outer.secret is not None and hmac.compare_digest(sig, "sha256=" + hmac.new(outer.secret.encode(), body, hashlib.sha256).hexdigest())
                self.send_response(204 if ok else 401)
                self.end_headers()
                if ok:
                    outer.events.put((self.headers.get("X-Drive-Event"), json.loads(body)))

            def log_message(self, *a):
                pass

        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", self.port), H)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    @property
    def url(self):
        return f"http://127.0.0.1:{self.port}/hook"

    def wait(self, n, timeout=60):
        """Collect events until n database.committed ones arrived (or the timeout)."""
        import time
        out, end = [], time.time() + timeout
        while len(out) < n and time.time() < end:
            try:
                typ, ev = self.events.get(timeout=max(0.1, end - time.time()))
            except queue.Empty:
                break
            if typ == "database.committed":
                out.append(ev)
        return out

    def close(self):
        self.server.shutdown()
