"""Offline publication contract. No real GitHub CLI, credentials, tag or release."""

import hashlib
import json
import os
from pathlib import Path
import runpy
import subprocess
import tempfile
import unittest
from unittest.mock import patch


ROOT = Path(__file__).resolve().parents[2]
PUBLISH = ROOT / '.github/scripts/publish-release.py'
REPO = 'fixture/tubo'
OBJECT = '1' * 40
STABLE = 'v0.99.1'
BETA = 'v0.99.1-beta.1'


class GitHub:
    def __init__(self, tag, fault):
        self.tag, self.fault = tag, fault
        self.releases = []
        self.writes = []
        self.assets = []
        self.ref_reads = 0
        self.calls = []
        if fault in ('existing', 'draft'):
            self.releases.append(dict(tag_name=tag, draft=fault == 'draft', id=7))

    def __call__(self, argv, **kwargs):
        assert argv[0] == 'gh' and '--clobber' not in argv
        assert argv[1] == 'api'
        path = argv[2]
        self.calls.append(path)
        typed = {arg for flag, arg in zip(argv, argv[1:]) if flag == '-F'}
        raw = {arg for flag, arg in zip(argv, argv[1:]) if flag == '-f'}
        if path == f'repos/{REPO}/releases':
            assert 'POST' in argv and 'draft=true' in typed and 'tag_name=' + self.tag in raw
            assert self.ref_reads == 1 and self.releases == []
            assert 'prerelease=' + str(self.tag == BETA).lower() in typed
            self.writes.append('draft')
            self.releases.append(dict(id=42, tag_name=self.tag, draft=True,
                                      prerelease=self.tag == BETA, assets=self.assets))
            return json.dumps(self.releases[-1])
        if path == f'repos/{REPO}/git/ref/tags/{self.tag}':
            self.ref_reads += 1
            if self.fault == f'deleted-{self.ref_reads}':
                raise subprocess.CalledProcessError(1, ['gh'])
            moved = self.fault == f'moved-{self.ref_reads}'
            return json.dumps({'object': {'sha': '2' * 40 if moved else OBJECT}})
        if path == f'repos/{REPO}/releases?per_page=100':
            assert '--paginate' in argv and '--slurp' in argv
            if self.fault == 'list-error':
                raise subprocess.CalledProcessError(1, ['gh'])
            return json.dumps([[], self.releases])
        if path.startswith(f'https://uploads.github.com/repos/{REPO}/releases/42/assets?name='):
            assert self.ref_reads >= 2 and self.releases[0]['draft']
            assert 'POST' in argv
            self.writes.append('upload')
            if self.fault == 'upload' and len(self.assets) == 2:
                raise subprocess.CalledProcessError(1, ['gh'])
            f = Path(argv[argv.index('--input') + 1])
            assert path.endswith('=' + f.name)
            asset = dict(name=f.name, state='uploaded', size=f.stat().st_size,
                         digest='sha256:' + hashlib.sha256(f.read_bytes()).hexdigest())
            self.assets.append(asset)
            return json.dumps(asset)
        if path == f'repos/{REPO}/releases/42':
            draft = self.releases[0]
            if 'PATCH' in argv:
                assert self.ref_reads == 3 and len(self.assets) == 5
                assert self.calls[-3:] == [path, f'repos/{REPO}/git/ref/tags/{self.tag}', path]
                assert typed == {'draft=false'}
                assert raw == ({'make_latest=false'} if self.tag == BETA else set())
                self.writes.append('publish')
                draft.update(draft=False, html_url='https://example.invalid/release')
            elif self.fault == 'digest':
                self.assets[0]['digest'] = 'sha256:' + '0' * 64
            elif self.fault == 'extra':
                self.assets.append(self.assets[-1])
            elif self.fault == 'wrong-tag':
                draft['tag_name'] = 'other'
            elif self.fault == 'wrong-channel':
                draft['prerelease'] = not draft['prerelease']
            return json.dumps(draft)
        raise AssertionError('unexpected GitHub operation')


class Publication(unittest.TestCase):
    def test_workflow(self):
        workflow = (ROOT / '.github/workflows/release.yml').read_text().split('\n  publish:\n')[1]
        self.assertNotIn('--clobber', workflow, 'must not replace published files')
        self.assertIn('python3 -I .github/scripts/publish-release.py', workflow)
        self.assertIn('ref: ${{ needs.prepare.outputs.commit }}', workflow)
        self.assertIn('persist-credentials: false', workflow)

    def exercise(self, tag=STABLE, fault=''):
        server = GitHub(tag, fault)
        with tempfile.TemporaryDirectory() as work:
            folder = Path(work) / 'release'
            folder.mkdir()
            lines = []
            for target in ('darwin_amd64', 'darwin_arm64', 'linux_amd64', 'linux_arm64'):
                name = f'tubo_{tag[1:]}_{target}.tar.gz'
                payload = target.encode()
                (folder / name).write_bytes(payload)
                lines.append(f'{hashlib.sha256(payload).hexdigest()}  {name}\n')
            if fault == 'missing':
                (folder / name).unlink()
            elif fault == 'corrupt':
                (folder / name).write_bytes(b'corrupt')
            elif fault == 'duplicate':
                lines.append(lines[0])
            (folder / 'SHA256SUMS.txt').write_text(''.join(lines))
            env = dict(PATH='', GH_REPO=REPO, TAG=tag, TAG_OBJECT=OBJECT,
                       GITHUB_REF='refs/tags/' + tag, GITHUB_ACTIONS='true')
            with patch.dict(os.environ, env, clear=True), patch('subprocess.check_output', server):
                old = os.getcwd()
                try:
                    os.chdir(work)
                    runpy.run_path(str(PUBLISH), run_name='__main__')
                except (SystemExit, subprocess.CalledProcessError) as exc:
                    if not fault or isinstance(exc, SystemExit) and exc.code in (None, 0):
                        raise
                else:
                    self.assertFalse(fault, 'invalid publication succeeded')
                finally:
                    os.chdir(old)
        return server.writes

    def test_channels(self):
        for tag in (STABLE, BETA):
            self.assertEqual(self.exercise(tag), ['draft'] + ['upload'] * 5 + ['publish'])

    def test_no_mutation(self):
        for fault in ('missing', 'corrupt', 'duplicate', 'existing', 'draft', 'deleted-1', 'moved-1', 'list-error'):
            with self.subTest(fault=fault):
                self.assertEqual(self.exercise(fault=fault), [])

    def test_never_publish_incomplete_or_changed_draft(self):
        for fault in ('moved-2', 'moved-3', 'deleted-3', 'upload', 'digest', 'extra', 'wrong-tag', 'wrong-channel'):
            with self.subTest(fault=fault):
                writes = self.exercise(BETA, fault)
                self.assertEqual(writes[0], 'draft')
                self.assertNotIn('publish', writes)
                if fault == 'moved-2':
                    self.assertNotIn('upload', writes)


if __name__ == '__main__':
    unittest.main()
