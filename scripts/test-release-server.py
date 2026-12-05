#!/usr/bin/env python3
"""Smoke-test a native server archive without root, systemd or routing changes."""
import base64
import hashlib
import http.client
import json
from pathlib import Path
import re
import ssl
import subprocess
import sys
import tarfile
import tempfile
import time

archive = Path(sys.argv[1]).resolve()
version = archive.name.split('_')[1]
with tempfile.TemporaryDirectory(prefix='morphnet-release-') as temporary:
    directory = Path(temporary)
    binary = directory / 'morphnet-server'
    with tarfile.open(archive, 'r:gz') as package:
        member = package.getmember('morphnet-server')
        assert member.isfile(), 'server archive member must be a regular file'
        binary.write_bytes(package.extractfile(member).read())
    binary.chmod(0o700)
    headers = subprocess.check_output(['readelf', '-l', str(binary)], text=True)
    assert 'INTERP' not in headers, 'published server must be statically linked'
    state = directory / 'state'
    certificate = None
    token = None

    def connect(address, fingerprint):
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
        context.check_hostname = False
        context.verify_mode = ssl.CERT_NONE
        context.minimum_version = ssl.TLSVersion.TLSv1_3
        host, port = address.rsplit(':', 1)
        conn = http.client.HTTPSConnection(host.strip('[]'), int(port), context=context, timeout=3)
        conn.connect()
        actual = hashlib.sha256(conn.sock.getpeercert(binary_form=True)).hexdigest()
        assert actual == fingerprint, 'unexpected TLS certificate'
        return conn

    def request(conn, method, path, body=None, cookie=None, csrf=None):
        headers = {'Content-Type': 'application/json'}
        if cookie:
            headers['Cookie'] = cookie
        if csrf:
            headers['X-CSRF-Token'] = csrf
        conn.request(method, path, body=None if body is None else json.dumps(body), headers=headers)
        response = conn.getresponse()
        data = response.read()
        return response.status, data, response.getheader('Set-Cookie')

    for boot in range(2):
        runtime_path = state / 'server-runtime.json'
        runtime_path.unlink(missing_ok=True)
        process = subprocess.Popen([
            str(binary), '--state-dir', str(state), '--listen', '127.0.0.1:0',
            '--dashboard-listen', '127.0.0.1:0', '--write-connection-file',
        ], stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True)
        try:
            deadline = time.monotonic() + 10
            while not runtime_path.exists() and time.monotonic() < deadline:
                assert process.poll() is None, 'release server exited before readiness'
                time.sleep(0.02)
            runtime = json.loads(runtime_path.read_text())
            dashboard = connect(runtime['dashboardListen'], runtime['dashboardFingerprint'])
            status, data, _ = request(dashboard, 'GET', '/healthz')
            assert status == 200 and json.loads(data)['ready'], 'dashboard not ready'
            status, html, _ = request(dashboard, 'GET', '/')
            assert status == 200 and b'MorphNet' in html, 'dashboard HTML not embedded'
            javascript = re.search(rb'src="([^"]+\.js)"', html).group(1).decode()
            status, script, _ = request(dashboard, 'GET', javascript)
            assert status == 200 and b'Network overview' in script, 'dashboard JavaScript not embedded'
            bootstrap = state / 'admin-bootstrap.txt'
            if boot == 0:
                password = bootstrap.read_text().split('Password: ')[1].strip()
            else:
                assert not bootstrap.exists(), 'password change retained bootstrap secret'
                password = 'release-smoke-new-password'
            status, data, cookie = request(dashboard, 'POST', '/admin/api/v1/login', {'username': 'admin', 'password': password})
            assert status == 200, 'release administrator login failed'
            csrf = json.loads(data)['csrf']
            cookie = cookie.split(';', 1)[0]
            status, data, _ = request(dashboard, 'GET', '/admin/api/v1/overview', cookie=cookie)
            assert status == 200 and json.loads(data)['version'] == version, 'release version missing'
            raw = (state / 'connection.txt').read_text().strip().split('morphnet://v1/')[1]
            profile = json.loads(base64.urlsafe_b64decode(raw + '=' * (-len(raw) % 4)))
            if boot == 0:
                certificate, token = profile['fingerprint'], profile['token']
                status, _, _ = request(dashboard, 'POST', '/admin/api/v1/password', {'current': password, 'password': 'release-smoke-new-password'}, cookie=cookie, csrf=csrf)
                assert status == 200, 'password change failed'
                status, _, _ = request(dashboard, 'GET', '/admin/api/v1/session', cookie=cookie)
                assert status == 401, 'password change retained administrator session'
            else:
                assert certificate == profile['fingerprint'] and token == profile['token'], 'restart replaced VPN identity'
            control = connect(runtime['controlListen'], profile['fingerprint'])
            control.request('GET', '/v1/info', headers={'Authorization': 'Bearer ' + profile['token']})
            response = control.getresponse()
            assert response.status == 200, 'preserved VPN credential failed'
            response.read()
            control.close()
            dashboard.close()
        finally:
            process.terminate()
            try:
                process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
                raise AssertionError('release server did not stop gracefully')
            process.stderr.close()
        assert process.returncode == 0, 'release server shutdown failed'
print('PASS release: static native server, embedded dashboard, pinned HTTPS, login/password change, restart and VPN identity preservation')
