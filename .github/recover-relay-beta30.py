import hashlib
import importlib.util
import json
import os
import pathlib
import subprocess
import sys
import urllib.parse
import urllib.request

REPOSITORY = 'Eitan-S-23/cc-connect'
TAG = 'fork-v1.5.1-beta.30+relay-review.1'
SOURCE = '1d739baf28d9e17723aeb4fa1f8d1d03bf2cfa58'
BUILD_RUN = 48181866483
ORIGINAL_DRAFT_URL = 'https://github.com/Eitan-S-23/cc-connect/releases/tag/untagged-b3119942a313d06ef846'
ALLOWED_CHANGES = {
    '.github/publish-fork-release.py', '.github/publish-fork-release-test.py',
    '.github/recover-relay-beta30.py', '.github/workflows/recover-relay-beta30.yml',
    '.trellis/spec/backend/release-first.md',
}


def main():
    root = pathlib.Path(os.environ['GITHUB_WORKSPACE']).resolve()
    assert pathlib.Path.cwd().resolve() == root
    assert os.environ['GITHUB_REPOSITORY'] == REPOSITORY
    assert os.environ['GITHUB_REF'] == 'refs/heads/ops/recover-relay-beta30'
    head = subprocess.check_output(['git', 'rev-parse', 'HEAD'], text=True).strip()
    assert head == os.environ['GITHUB_SHA']
    tagged = subprocess.check_output(['git', 'rev-parse', TAG + '^{commit}'], text=True).strip()
    assert tagged == SOURCE
    changed = set(subprocess.check_output(['git', 'diff', '--name-only', SOURCE, head], text=True).splitlines())
    assert changed == ALLOWED_CHANGES, 'Recovery must only change the publisher, its tests, workflow and specification'
    spec = importlib.util.spec_from_file_location('publisher', root / '.github/publish-fork-release.py')
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    publisher = module.Publisher(REPOSITORY, TAG, {}, os.environ['GH_TOKEN'])
    run = publisher.request('actions/runs/' + str(BUILD_RUN))
    assert (run['head_sha'], run['head_branch'], run['name'], run['status'], run['conclusion']) == (
        SOURCE, TAG, 'Release (fork)', 'completed', 'failure')
    jobs = publisher.request('actions/runs/' + str(BUILD_RUN) + '/jobs?per_page=100')['jobs']
    for name in ['verify', 'windows_verify / windows']:
        assert next(j for j in jobs if j['name'] == name)['conclusion'] == 'success'
    builds = [j for j in jobs if j['name'].startswith('build (')]
    assert len(builds) == 6 and all(j['conclusion'] == 'success' for j in builds)
    release_job = next(j for j in jobs if j['name'] == 'release')
    assert release_job['conclusion'] == 'failure'
    assert [s['name'] for s in release_job['steps'] if s['conclusion'] == 'failure'] == ['Create complete draft and publish Release']
    assert next(s for s in release_job['steps'] if s['name'] == 'Verify updater contracts against all release archives')['conclusion'] == 'success'
    for identity, name in [(48179176735, 'Release (fork)'), (48179176581, 'Relay Live Verification')]:
        previous = publisher.request('actions/runs/' + str(identity))
        assert (previous['head_sha'], previous['name'], previous['status'], previous['conclusion']) == (SOURCE, name, 'completed', 'success')
    obj = publisher.request('git/ref/tags/' + urllib.parse.quote(TAG, safe=''))['object']
    if obj['type'] == 'tag':
        obj = publisher.request('git/tags/' + obj['sha'])['object']
    assert obj['type'] == 'commit' and obj['sha'] == SOURCE
    if sys.argv[1:] == ['verify']:
        print('Original tagged source, full/focused checks, six builds and archive contracts verified.')
        return
    assert sys.argv[1:] == ['publish']
    artifacts = sorted((root / 'dist').iterdir())
    assert len(artifacts) == 7 and all(p.is_file() and p.resolve().is_relative_to(root) for p in artifacts)
    publisher.expected = {p.name: (p.stat().st_size, hashlib.sha256(p.read_bytes()).hexdigest()) for p in artifacts}
    assert 'checksums.txt' in publisher.expected
    release = publisher.lookup()
    assert release is not None, 'Original draft absent; recovery never creates a new release'
    if release['draft']:
        assert release['html_url'] == ORIGINAL_DRAFT_URL, 'Not the draft created by the original build run'
    published = publisher.publish_verified(release)
    assert published['id'] == release['id'] and published['draft'] is False
    public = urllib.request.Request(
        'https://api.github.com/repos/' + REPOSITORY + '/releases/tags/' + urllib.parse.quote(TAG, safe=''),
        headers={'User-Agent': 'cc-connect-release-recovery'})
    with urllib.request.urlopen(public, timeout=45) as response:
        visible = json.load(response)
    assert visible['id'] == published['id'] and visible['draft'] is False
    publisher.verify(visible, False)
    for asset in visible['assets']:
        request = urllib.request.Request(asset['browser_download_url'], headers={'User-Agent': 'cc-connect-release-recovery'})
        with publisher.opener.open(request, timeout=45) as response:
            body = response.read((100 << 20) + 1)
        size, digest = publisher.expected[asset['name']]
        assert len(body) == size and hashlib.sha256(body).hexdigest() == digest
    print(json.dumps({'tag': TAG, 'sha': SOURCE, 'build_run': BUILD_RUN, 'release_id': visible['id'],
                      'draft': False, 'verified_assets': 7, 'assets_replaced': False}))


if __name__ == '__main__':
    main()
