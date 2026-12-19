#!/usr/bin/env python3
"""Read signed-in Codex limits locally and deliver only quota windows over SSH."""

import argparse
import datetime as dt
import json
import select
import shlex
import subprocess
import sys
import time


REMOTE = r'''
import http.cookiejar
import json
import re
import subprocess
import sys
import urllib.request

data = sys.stdin.buffer.read(4096)
if len(data) > 2048:
    raise SystemExit('Codex snapshot too large')
logs = subprocess.run(['journalctl', '-u', 'dashboardos.service', '--no-pager', '-o', 'cat', '-n', '120'],
                      capture_output=True, text=True, timeout=8, check=True).stdout
codes = re.findall(r'Parringskode \(hold privat\): ([0-9a-f]{48})', logs)
if not codes:
    raise SystemExit('DashboardOS pairing code unavailable (is HTML login enabled?)')
opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
def request(path, method, payload):
    req = urllib.request.Request('http://127.0.0.1:8080' + path,
                                 data=json.dumps(payload).encode(), method=method,
                                 headers={'Content-Type': 'application/json'})
    with opener.open(req, timeout=8) as response:
        response.read(4096)
request('/api/pair', 'POST', {'code': codes[-1]})
try:
    request('/api/codex', 'PUT', json.loads(data))
finally:
    request('/api/pair/end', 'POST', {})
'''


def codex_limits():
    process = subprocess.Popen(['codex', 'app-server'], stdin=subprocess.PIPE,
                               stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                               bufsize=0)
    def send(message):
        process.stdin.write((json.dumps(message) + '\n').encode())
        process.stdin.flush()
    try:
        send({'method': 'initialize', 'id': 0, 'params': {
            'clientInfo': {'name': 'dashboardos', 'title': 'DashboardOS', 'version': '1.0'}}})
        end = time.monotonic() + 20
        account = None
        while time.monotonic() < end:
            ready, _, _ = select.select([process.stdout], [], [], min(end - time.monotonic(), 1))
            if not ready:
                continue
            line = process.stdout.readline()
            if not line:
                raise ValueError('Codex app-server closed without a response')
            message = json.loads(line)
            if message.get('error'):
                raise ValueError('Codex app-server could not read account limits')
            if message.get('id') == 0:
                send({'method': 'initialized', 'params': {}})
                send({'method': 'account/read', 'id': 1, 'params': {'refreshToken': False}})
            elif message.get('id') == 1:
                account = (message.get('result') or {}).get('account') or {}
                if account.get('type') != 'chatgpt':
                    raise ValueError('Codex must be signed in with ChatGPT, not an API key')
                send({'method': 'account/rateLimits/read', 'id': 2})
            elif message.get('id') == 2:
                limits = (message.get('result') or {}).get('rateLimitsByLimitId') or {}
                bucket = limits.get('codex') or (message.get('result') or {}).get('rateLimits') or {}
                if bucket.get('limitId') != 'codex':
                    raise ValueError('Codex quota bucket unavailable')
                now = dt.datetime.now(dt.timezone.utc)
                result = {'updatedAt': now.isoformat().replace('+00:00', 'Z')}
                for name in ('primary', 'secondary'):
                    window = bucket.get(name)
                    if window is not None:
                        percent, minutes, reset = (window.get(k) for k in
                                                   ('usedPercent', 'windowDurationMins', 'resetsAt'))
                        if (type(percent) is not int or not 0 <= percent <= 100 or
                            type(minutes) is not int or not 1 <= minutes <= 20160 or
                            type(reset) is not int):
                            raise ValueError('Codex returned an invalid quota window')
                        resets = dt.datetime.fromtimestamp(reset, dt.timezone.utc)
                        if not now - dt.timedelta(minutes=1) <= resets <= now + dt.timedelta(days=15):
                            raise ValueError('Codex returned an invalid reset time')
                        result[name] = {'usedPercent': percent, 'windowDurationMins': minutes,
                                        'resetsAt': resets.isoformat().replace('+00:00', 'Z')}
                if 'primary' not in result and 'secondary' not in result:
                    raise ValueError('Codex quota windows unavailable')
                return result
        raise TimeoutError('Codex app-server timed out')
    finally:
        process.kill()
        process.communicate(timeout=5)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--host', default='christian@dashboardos.local', help='SSH destination for the Pi')
    parser.add_argument('--check', action='store_true', help='verify Codex without contacting the Pi')
    args = parser.parse_args()
    snapshot = codex_limits()
    if args.check:
        print('Signed-in Codex quota windows available; no data sent.')
        return
    subprocess.run(['ssh', '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=8', args.host,
                    'python3 -c ' + shlex.quote(REMOTE)], input=json.dumps(snapshot).encode(),
                   stdout=subprocess.DEVNULL, check=True, timeout=30)
    print('Codex quota windows synced to DashboardOS.')


if __name__ == '__main__':
    try:
        main()
    except (ValueError, TimeoutError, OSError, subprocess.SubprocessError) as error:
        print('Codex sync failed: ' + str(error), file=sys.stderr)
        sys.exit(1)
