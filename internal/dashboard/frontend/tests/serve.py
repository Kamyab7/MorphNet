"""Run an isolated transport-only server for browser tests; no host routing changes."""
import os
import pathlib
import shutil
import signal
import subprocess

root = pathlib.Path(__file__).resolve().parents[4]
state = pathlib.Path(os.environ['MORPHNET_E2E_STATE'])
binary = state / 'morphnet-server'
subprocess.run(['go', 'build', '-o', str(binary), './cmd/server'], cwd=root, check=True)
server = subprocess.Popen([str(binary), '--state-dir', str(state), '--listen', '127.0.0.1:18443', '--advertise', '127.0.0.1:18443', '--dashboard-listen', '127.0.0.1:18444', '--write-connection-file'], cwd=root)
def stop(*_):
    server.terminate()
    try:
        server.wait(timeout=10)
    except subprocess.TimeoutExpired:
        server.kill()
        server.wait()
signal.signal(signal.SIGTERM, stop)
signal.signal(signal.SIGINT, stop)
try:
    server.wait()
finally:
    stop()
    shutil.rmtree(state, ignore_errors=True)
