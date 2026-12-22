"""Fake core-api so the Go services can be developed without the real one.

Run:  python contracts/stub_core.py
Env:  INTERNAL_TOKEN, STUB_PORT (8010), STUB_IMAGE, STUB_APP_PORT (8000)
Only the slug "hello" exists.
"""

import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

TOKEN = os.getenv("INTERNAL_TOKEN", "dev-token")


class Handler(BaseHTTPRequestHandler):
    def reply(self, code, body=None):
        data = b"" if body is None else json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def authorized(self):
        if self.headers.get("X-Internal-Token") == TOKEN:
            return True
        self.reply(401, {"error": "unauthorized"})
        return False

    def do_GET(self):
        if not self.authorized():
            return
        if self.path != "/internal/runtime/hello":
            return self.reply(404, {"error": "project_not_found"})
        self.reply(200, {
            "project_id": "22222222-2222-2222-2222-222222222222",
            "slug": "hello",
            "deployment_id": "11111111-1111-1111-1111-111111111111",
            "image": os.getenv("STUB_IMAGE", "localhost:5001/hello:test"),
            "port": int(os.getenv("STUB_APP_PORT", "8000")),
            "env": {"GREETING": "hello from stub"},
        })

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        if not self.authorized():
            return
        body = json.loads(raw or b"{}")
        print(self.path, body, flush=True)
        if self.path.endswith("/status"):
            return self.reply(200, {"status": body.get("status")})
        if self.path.endswith("/logs"):
            return self.reply(204)
        self.reply(404, {"error": "not_found"})


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", int(os.getenv("STUB_PORT", "8010"))), Handler).serve_forever()
