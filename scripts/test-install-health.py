#!/usr/bin/env python3
"""Exercise the installer's real pinned-TLS readiness probe on loopback only."""
import base64
import hashlib
import http.server
import json
from pathlib import Path
import ssl
import subprocess
import tempfile
import threading

root = Path(__file__).resolve().parents[1]
with tempfile.TemporaryDirectory() as directory:
    directory = Path(directory)
    key, cert = directory / "key.pem", directory / "cert.pem"
    subprocess.run([
        "openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
        "-subj", "/CN=installer-test", "-keyout", str(key), "-out", str(cert),
    ], check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    state = {"ready": True, "requests": 0}

    class Handler(http.server.BaseHTTPRequestHandler):
        def handle(self):
            try:
                super().handle()
            except (BrokenPipeError, ConnectionResetError, ssl.SSLEOFError):
                pass  # Expected when the probe rejects the pin before HTTP.

        def log_message(self, *_):
            pass

        def do_GET(self):
            state["requests"] += 1
            if self.path == '/healthz':
                assert self.headers.get('Authorization') is None, 'VPN credential sent to dashboard health endpoint'
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps({'ready': True, 'routing': state['ready']}).encode())
                return
            authenticated = self.headers.get("Authorization") == "Bearer installer-test-credential"
            self.send_response(200 if authenticated else 401)
            self.end_headers()
            self.wfile.write(json.dumps({"vpnAvailable": state["ready"]}).encode())

    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    context.minimum_version = ssl.TLSVersion.TLSv1_3
    context.load_cert_chain(cert, key)
    server.socket = context.wrap_socket(server.socket, server_side=True)
    worker = threading.Thread(target=server.serve_forever, daemon=True)
    worker.start()
    port = server.server_port
    fingerprint = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text())).hexdigest()
    profile = {"endpoint": f"vpn.example.com:{port}", "fingerprint": fingerprint, "token": "installer-test-credential"}

    def probe(expected):
        data = base64.urlsafe_b64encode(json.dumps(profile).encode()).decode().rstrip("=")
        (directory / "connection.txt").write_text("morphnet://v1/" + data)
        result = subprocess.run([
            "bash", "-c", 'source "$1"; STATE_DIR=$2; ADVERTISE=vpn.example.com; PORT=$3; verify_server',
            "installer-test", str(root / "scripts/install-server.sh"), str(directory), str(port),
        ], capture_output=True, timeout=5)
        assert (result.returncode == 0) == expected, result.stderr
        assert b"installer-test-credential" not in result.stdout + result.stderr

    try:
        probe(True)
        state["ready"] = False
        probe(False)
        state["ready"] = True
        requests = state["requests"]
        profile["fingerprint"] = "0" * 64
        probe(False)
        assert state["requests"] == requests, "credentials sent before certificate pin validation"
        profile["fingerprint"] = fingerprint
        profile["endpoint"] = f"wrong.example.com:{port}"
        probe(False)
        # Dashboard readiness remains usable when legacy VPN access has been disabled.
        runtime = {'endpoint': f'vpn.example.com:{port}', 'dashboardListen': f'127.0.0.1:{port}', 'dashboardFingerprint': fingerprint}
        runtime_path = directory / 'server-runtime.json'
        runtime_path.write_text(json.dumps(runtime))
        probe(True)
        state['ready'] = False
        probe(False)
        state['ready'] = True
        requests = state['requests']
        runtime['dashboardFingerprint'] = '0' * 64
        runtime_path.write_text(json.dumps(runtime))
        probe(False)
        assert state['requests'] == requests, 'dashboard HTTP sent before certificate pin validation'
    finally:
        server.shutdown()
        server.server_close()
        worker.join(timeout=5)
print("PASS installer: real TLS readiness, missing routing, wrong endpoint/pin, credential redaction, dashboard readiness with legacy access disabled")
