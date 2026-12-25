#!/usr/bin/python3
"""Forced command for the public editor's restricted SSH key on the TV Pi."""

import http.cookiejar
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import time
import urllib.request


def invocation():
    return subprocess.check_output(['systemctl', 'show', 'dashboardos.service', '-p',
                                    'InvocationID', '--value'], text=True, timeout=5).strip()


def session(instance):
    # Reuse a valid session after a network outage, even after the journal rotates.
    folder = Path.home() / '.cache/dashboardos-link'
    folder.mkdir(mode=0o700, parents=True, exist_ok=True)
    cache = folder / 'session'
    if cache.exists():
        saved = cache.read_text().splitlines()
        if len(saved) == 2 and saved[0] == instance:
            return saved[1]
    log = subprocess.check_output(['journalctl', '_SYSTEMD_INVOCATION_ID=' + instance,
                                   '-n', '120', '-o', 'cat', '--no-pager'], text=True, timeout=8)
    code = re.search(r'Parringskode \(hold privat\): ([0-9a-f]{48})', log)
    if not code:
        sys.exit(1)
    jar = http.cookiejar.CookieJar()
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), urllib.request.HTTPCookieProcessor(jar))
    req = urllib.request.Request('http://127.0.0.1:8080/api/pair',
                                 data=json.dumps({'code': code[1]}).encode(),
                                 headers={'Content-Type': 'application/json'})
    with opener.open(req, timeout=8):
        value = next(c.value for c in jar if c.name == 'dashboard_session')
    cache.write_text(instance + '\n' + value)
    return value


command = os.environ.get('SSH_ORIGINAL_COMMAND')
if command == 'stream':
    os.execl('/usr/bin/nc', 'nc', '-w', '50', '127.0.0.1', '8080')
if command != 'session':
    sys.exit(1)
os.umask(0o077)
instance = invocation()
if not instance:
    sys.exit(1)
value = session(instance)
if not re.fullmatch('[0-9a-f]{48}', value):
    sys.exit(1)
# stdout is redirected to a private file by the editor host, never the journal.
sys.stdout.write(value)
sys.stdout.flush()
while invocation() == instance:
    time.sleep(15)
