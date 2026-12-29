"""Publish only a new, complete GitHub release. Never resume or replace one."""

import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys


def api(path, *args):
    return json.loads(subprocess.check_output(['gh', 'api', path, *args]))


def digest(path):
    h = hashlib.sha256()
    with path.open('rb') as src:
        for chunk in iter(lambda: src.read(1024 * 1024), b''):
            h.update(chunk)
    return h.hexdigest()


def checked_assets(version):
    folder = Path('release')
    names = [f'tubo_{version}_{target}.tar.gz' for target in
             ('darwin_amd64', 'darwin_arm64', 'linux_amd64', 'linux_arm64')]
    manifest = 'SHA256SUMS.txt'
    if {p.name for p in folder.iterdir()} != {*names, manifest}:
        sys.exit('expected exactly four release archives and SHA256SUMS.txt')
    assets = {}
    for name in [*names, manifest]:
        path = folder / name
        if path.is_symlink() or not path.is_file() or not path.stat().st_size:
            sys.exit('expected non-empty regular release files')
        assets[name] = (path.stat().st_size, 'sha256:' + digest(path))
    expected = ''.join(f'{assets[name][1][7:]}  {name}\n' for name in names)
    if (folder / manifest).read_bytes() != expected.encode('ascii'):
        sys.exit('release manifest does not match archives')
    return assets


def main():
    repo, tag, obj = (os.environ[k] for k in ('GH_REPO', 'TAG', 'TAG_OBJECT'))
    if not (os.environ.get('GITHUB_ACTIONS') == 'true'
            and os.environ.get('GITHUB_REF') == 'refs/tags/' + tag
            and re.fullmatch(r'v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?', tag)
            and re.fullmatch('[0-9a-f]{40}', obj)):
        sys.exit('expected the prepared release tag in GitHub Actions')
    preview = '-' in tag
    assets = checked_assets(tag[1:])
    releases = f'repos/{repo}/releases'

    def verify_tag():
        ref = api(f'repos/{repo}/git/ref/tags/{tag}')
        if ref['object']['sha'] != obj:
            sys.exit('release tag changed after preparation')

    # Include drafts. A lookup failure must not be interpreted as absence.
    pages = api(releases + '?per_page=100', '--paginate', '--slurp')
    if any(r['tag_name'] == tag for page in pages for r in page):
        sys.exit('release or draft already exists; inspect it manually')
    verify_tag()
    draft = api(releases, '-X', 'POST', '-f', 'tag_name=' + tag, '-f', 'name=' + tag,
                '-F', 'draft=true', '-F', 'generate_release_notes=true',
                '-F', 'prerelease=' + str(preview).lower())
    rid = draft['id']
    endpoint = f'{releases}/{rid}'

    def check_release(info, is_draft):
        if (info['id'] != rid or info['tag_name'] != tag or info['draft'] is not is_draft
                or info['prerelease'] is not preview):
            sys.exit('unexpected release identity, state or channel')

    check_release(draft, True)
    verify_tag()
    for name in assets:
        api(f'https://uploads.github.com/{endpoint}/assets?name={name}',
            '-X', 'POST', '-H', 'Content-Type: application/octet-stream',
            '--input', str(Path('release') / name))

    staged = api(endpoint)
    check_release(staged, True)
    uploaded = {a['name']: (a['size'], a['digest']) for a in staged['assets']
                if a['state'] == 'uploaded'}
    if len(staged['assets']) != len(assets) or uploaded != assets:
        sys.exit('draft assets do not match verified local files')
    verify_tag()
    channel = ['-f', 'make_latest=false'] if preview else []
    published = api(endpoint, '-X', 'PATCH', '-F', 'draft=false', *channel)
    check_release(published, False)
    print(published['html_url'])


if __name__ == '__main__':
    main()
