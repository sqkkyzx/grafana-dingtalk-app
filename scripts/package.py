"""Build unsigned Grafana app archives from an explicit list of files."""
from pathlib import Path
import hashlib
import json
import os
import subprocess
import sys
import tempfile
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / 'artifacts'
DIST = ROOT / 'dist'
SUPPORTED = {'linux-amd64', 'linux-arm64', 'darwin-arm64', 'darwin-amd64'}


def package(target):
    system, arch = target.split('-')
    manifest = json.loads((DIST / 'plugin.json').read_text())
    name, version = manifest['id'], manifest['info']['version']
    assert version == json.loads((ROOT / 'package.json').read_text())['version']
    binary = manifest['executable'] + '_' + system + '_' + arch
    dst = OUT / f'{name}-{version}-{target}.zip'
    with tempfile.TemporaryDirectory() as tmp:
        exe = Path(tmp) / binary
        subprocess.run(['go', 'build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w',
                        '-o', exe, './cmd/plugin'], cwd=ROOT, check=True,
                       env=dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED='0'))
        contents = {
            binary: exe,
            'plugin.json': DIST / 'plugin.json',
            'img/logo.svg': DIST / 'img/logo.svg',
            'module.js': DIST / 'module.js',
            'README.md': ROOT / 'README.md',
            'docs/dingtalk.md': ROOT / 'docs/dingtalk.md',
        }
        with ZipFile(dst, 'w') as archive:
            for filename, source in contents.items():
                info = ZipInfo(name + '/' + filename)
                info.create_system = 3
                info.external_attr = (0o100755 if filename == binary else 0o100644) << 16
                archive.writestr(info, source.read_bytes(), compress_type=ZIP_DEFLATED)
    with ZipFile(dst) as archive:
        assert archive.testzip() is None
        assert (archive.getinfo(name + '/' + binary).external_attr >> 16) & 0o111
    return hashlib.sha256(dst.read_bytes()).hexdigest() + '  ' + dst.name


if __name__ == '__main__':
    targets = sys.argv[1:] or ['linux-amd64', 'linux-arm64']
    if not set(targets).issubset(SUPPORTED):
        raise SystemExit('Supported targets: ' + ', '.join(sorted(SUPPORTED)))
    OUT.mkdir(exist_ok=True)
    subprocess.run(['npm', 'run', 'build'], cwd=ROOT, check=True)
    lines = [package(t) for t in targets]
    (OUT / 'SHA256SUMS').write_text('\n'.join(lines) + '\n')
    print(*lines, sep='\n')
