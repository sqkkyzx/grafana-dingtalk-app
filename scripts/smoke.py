"""Run an isolated Grafana instance. No real DingTalk or Grafana credentials."""
import base64
import contextlib
import hashlib
import hmac
import json
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[1]
PLUGIN = 'sqkkyzx-dingtalk-app'
APP = '/api/plugins/' + PLUGIN
RES = APP + '/resources'
RECEIVERS = '/apis/notifications.alerting.grafana.app/v1beta1/namespaces/default/receivers'
RULES = '/api/v1/provisioning/alert-rules'
opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))


def wait_for(test, seconds=30):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        if result := test():
            return result
        time.sleep(.3)
    raise TimeoutError(test.__name__)


class Grafana:
    def __init__(self, home, tmp):
        self.tmp = tmp
        self.home = home
        self.secret = secrets.token_hex(32)
        self.password = secrets.token_hex(20)
        self.auth = 'Basic ' + base64.b64encode(f'admin:{self.password}'.encode()).decode()
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            port = sock.getsockname()[1]
        self.url = f'http://127.0.0.1:{port}'
        self.config = tmp / 'grafana.ini'
        self.config.write_text(f"""
[paths]
data = {tmp}/data
plugins = {tmp}/plugins
logs = {tmp}/logs
provisioning = {tmp}/provisioning
[plugins]
preinstall_disabled = true
allow_loading_unsigned_plugins = {PLUGIN}
[plugin.{PLUGIN}]
data_dir = {tmp}/cards
[server]
http_addr = 127.0.0.1
http_port = {port}
root_url = {self.url}/
[security]
admin_password = {self.password}
[analytics]
reporting_enabled = false
check_for_updates = false
check_for_plugin_updates = false
[unified_alerting]
min_interval = 10s
alertmanager_config_poll_interval = 1s
[log]
mode = console
""")
        target = tmp / 'plugins' / PLUGIN
        shutil.copytree(ROOT / 'dist', target, ignore=shutil.ignore_patterns('gpx_*', 'MANIFEST.txt'))
        suffix = subprocess.check_output(['go', 'env', 'GOOS', 'GOARCH'], text=True).split()
        binary = target / ('gpx_dingtalk_' + '_'.join(suffix))
        subprocess.run(['go', 'build', '-tags', 'smoke', '-o', binary, './internal/smoke'], cwd=ROOT, check=True)
        self.journal = tmp / 'cards' / 'calls.jsonl'
        for part in ('alerting', 'dashboards', 'datasources', 'plugins'):
            (tmp / 'provisioning' / part).mkdir(parents=True, exist_ok=True)

    @contextlib.contextmanager
    def run(self):
        env = {k: os.environ[k] for k in ('PATH', 'HOME', 'TMPDIR') if k in os.environ}
        with open(self.tmp / 'server.log', 'ab') as log:
            proc = subprocess.Popen([self.home / 'bin/grafana', 'server', '--homepath', self.home,
                                     '--config', self.config], cwd=self.home, env=env, stdout=log, stderr=log)

            def ready():
                if proc.poll() is not None:
                    raise RuntimeError('Grafana exited')
                try:
                    return self.api('/api/health')['database'] == 'ok'
                except (OSError, AssertionError):
                    return False

            try:
                wait_for(ready)
                yield
            finally:
                proc.terminate()
                proc.wait(timeout=20)

    def api(self, path, obj=None, method=None, token=None, expected=None, headers=None):
        body = json.dumps(obj).encode() if obj is not None else None
        auth = 'Bearer ' + token if token else self.auth
        req = urllib.request.Request(self.url + path, data=body, method=method,
            headers={'Authorization': auth, 'Content-Type': 'application/json', **(headers or {})})
        try:
            res = opener.open(req, timeout=10)
        except urllib.error.HTTPError as exc:
            res = exc
        with res:
            data = res.read()
            if not (res.code == expected if expected else 200 <= res.code < 300):
                raise AssertionError(f'{req.get_method()} {path} returned {res.code}')
            return json.loads(data) if data else None

    def calls(self):
        if not self.journal.exists():
            return []
        return [json.loads(row) for row in self.journal.read_text().splitlines() if row]

    def configure(self):
        channel = {'id': 'demo', 'name': 'Card Smoke', 'groupId': 'cidSmoke', 'templateId': 'offline'}
        cfg = {'clientId': 'offline', 'channels': [channel], 'retentionDays': 30, 'repeatMode': 'update'}
        self.api(APP + '/settings', {'enabled': True, 'jsonData': cfg,
                 'secureJsonData': {'clientSecret': secrets.token_hex(24), 'hmacSecret': self.secret}})
        state = self.api(APP + '/settings')
        assert state['enabled'] and state['secureJsonFields']['hmacSecret']
        assert self.secret not in json.dumps(state)
        assert self.api(RES + '/resume', {})['ok']
        assert self.api(RES + '/pause', {})['ok']
        self.api(RES + '/records', expected=503)
        # A normal save without new secrets must preserve the encrypted values.
        self.api(APP + '/settings', {'enabled': True, 'jsonData': cfg, 'secureJsonData': {}})
        assert self.api(RES + '/resume', {})['ok']
        assert self.api(RES + '/check', {})['ok']
        assert self.api(RES + '/verify', {'hmacSecret': self.secret})['ok']
        account = self.api('/api/serviceaccounts', {'name': 'local-sender', 'role': 'Viewer'})
        token = self.api(f'/api/serviceaccounts/{account["id"]}/tokens', {'name': 'local'})['key']
        assert self.api(RES + '/ingress-identity', token=token)['orgId'] == 1
        self.api(RES + '/ingress-identity', expected=403)
        self.api(RES + '/records', token=token, expected=403)
        for action in ('retry', 'confirm', 'pause', 'resume'):
            self.api(RES + '/' + action, {'id': 'x'}, token=token, expected=403)
        self.api(RES + '/verify', {}, token=token, expected=403)
        self.api(RES + '/check', {}, token=token, expected=403)
        self.api(RES + '/alerts', {}, token=token, expected=401)
        # Use the actual UI's request builder, including its secret and header paths.
        js = """const {buildReceiver}=require('./src/model.ts');
          const args=JSON.parse(require('fs').readFileSync(0,'utf8'));
          process.stdout.write(JSON.stringify(buildReceiver(...args)));"""
        result = subprocess.run(['node', '--require', 'tsx/cjs', '-e', js], cwd=ROOT, check=True,
            input=json.dumps([channel, self.url + RES + '/alerts', self.secret, token]), text=True, capture_output=True)
        receiver = json.loads(result.stdout)
        created = self.api(RECEIVERS, receiver)
        saved = self.api(RECEIVERS + '/' + created['metadata']['name'])
        assert token not in json.dumps(saved) and self.secret not in json.dumps(saved)
        assert saved['spec']['title'] == channel['name']
        print('App, credentials, Viewer restrictions and contact creation OK', flush=True)
        return token

    def alert(self, token, status):
        a = {'status': status, 'fingerprint': 'smoke', 'startsAt': '2026-01-01T00:00:00Z',
             'labels': {'alertname': 'Synthetic test', 'device_name': 'example'}}
        if status == 'resolved':
            a['endsAt'] = '2026-01-01T00:05:00Z'
        obj = {'receiver': 'Card Smoke', 'orgId': 1, 'status': status, 'alerts': [a]}
        ts = str(int(time.time()))
        signature = hmac.new(self.secret.encode(), (ts + ':' + json.dumps(obj)).encode(), hashlib.sha256).hexdigest()
        self.api(RES + '/alerts', obj, token=token, expected=202,
                 headers={'X-Alert-Timestamp': ts, 'X-Alert-Signature': signature})

    def live_rule(self):
        self.api('/api/v1/provisioning/policies', {
            'receiver': 'Card Smoke', 'group_by': ['alertname'], 'group_wait': '0s',
            'group_interval': '2s', 'repeat_interval': '1h',
        }, method='PUT')
        self.api('/api/folders', {'uid': 'smoke', 'title': 'Smoke'})
        rule = {'uid': 'smoke-rule', 'title': 'Native alert', 'ruleGroup': 'Smoke', 'folderUID': 'smoke',
                'noDataState': 'OK', 'execErrState': 'Error', 'for': '0s', 'condition': 'A',
                'notification_settings': {'receiver': 'Card Smoke', 'group_wait': '0s', 'group_interval': '1s'},
                'data': [{'refId': 'A', 'datasourceUid': '__expr__',
                          'relativeTimeRange': {'from': 60, 'to': 0},
                          'model': {'refId': 'A', 'type': 'math', 'expression': '1 > 0',
                                    'datasource': {'type': '__expr__', 'uid': '__expr__'}}}]}
        offset = len(self.calls())
        self.api(RULES, rule)
        group_path = '/api/v1/provisioning/folder/smoke/rule-groups/Smoke'
        group = self.api(group_path)
        group['interval'] = 10
        self.api(group_path, group, method='PUT')
        wait_for(lambda: len(self.calls()) > offset, 80)
        print('Native rule firing received', flush=True)
        rule['data'][0]['model']['expression'] = '1 < 0'
        self.api(RULES + '/smoke-rule', rule, method='PUT')
        wait_for(lambda: len(self.calls()) > offset+1, 80)
        create, update = self.calls()[offset:offset+2]
        assert create == ['POST', update[1], 'firing'] and update[::2] == ['PUT', 'resolved']
        print('Grafana evaluation → native Webhook → same card resolved OK', flush=True)


def main():
    with tempfile.TemporaryDirectory(prefix='dingtalk-smoke-') as tmp:
        g = Grafana(Path(sys.argv[1]).resolve(), Path(tmp))
        with g.run():
            token = g.configure()
            g.alert(token, 'firing')
            wait_for(lambda: len(g.calls()) == 1)
            wait_for(lambda: g.api(RES + '/records')['records'][0]['delivery'] == 'sent')
        with g.run():
            assert g.api(APP + '/health', token=token)['status'] == 'OK'
            g.alert(token, 'resolved')
            wait_for(lambda: len(g.calls()) == 2)
            g.alert(token, 'firing')
            g.alert(token, 'resolved')
            first, second = g.calls()
            assert first == ['POST', second[1], 'firing'] and second[::2] == ['PUT', 'resolved']
            assert g.api(RES + '/records')['records'][0]['status'] == 'resolved'
            print('Restart, same card, delayed firing and duplicate resolution OK', flush=True)
            g.live_rule()
            assert len(g.calls()) == 4


if __name__ == '__main__':
    main()
