import hashlib
import json
import os
import pathlib
import subprocess
import urllib.parse
import urllib.request


REPOSITORY = 'Eitan-S-23/cc-connect'
TAG = 'fork-v1.5.1-beta.33+relay-bindings.1'
SOURCE_SHA = '3014c6ca01d9e97fde7399af5a01af24b9ff96db'
SOURCE_RUN = 48597829073
RECOVERY_REF = 'refs/heads/ops/recover-beta33-release-48597829073'
INITIAL_RECOVERY_COMMIT = '7a85c32c489c53e051dff23690fa9ce7b7c88f85'
PLATFORMS = (
    ('linux', 'amd64', 'cc-connect-linux-amd64'),
    ('linux', 'arm64', 'cc-connect-linux-arm64'),
    ('darwin', 'amd64', 'cc-connect-darwin-amd64'),
    ('darwin', 'arm64', 'cc-connect-darwin-arm64'),
    ('windows', 'amd64', 'cc-connect-windows-amd64'),
    ('windows', 'arm64', 'cc-connect-windows-arm64'),
)
EXPECTED_JOBS = {
    'verify', 'windows_verify / windows',
    'build (linux, amd64)', 'build (linux, arm64)',
    'build (darwin, amd64)', 'build (darwin, arm64)',
    'build (windows, amd64)', 'build (windows, arm64)',
}


class SafeRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        if urllib.parse.urlparse(newurl).scheme != 'https':
            raise RuntimeError('GitHub asset redirect must use HTTPS')
        redirected = super().redirect_request(req, fp, code, msg, headers, newurl)
        if urllib.parse.urlparse(newurl).netloc != urllib.parse.urlparse(req.full_url).netloc:
            redirected.remove_header('Authorization')
        return redirected


def workspace_paths():
    root = pathlib.Path(os.environ['GITHUB_WORKSPACE']).resolve(strict=True)
    recovery = root / '.cache' / 'beta33-recovery'
    artifacts = recovery / 'artifacts'
    dist = recovery / 'dist'
    for target in (recovery, artifacts, dist, *(artifacts / (os_name + '-' + arch) for os_name, arch, _ in PLATFORMS)):
        resolved_parent = target.parent.resolve(strict=False)
        resolved = resolved_parent / target.name
        if resolved != root and root not in resolved.parents:
            raise RuntimeError('Controlled recovery output escapes GITHUB_WORKSPACE')
        parent = target.parent
        while parent != root:
            if parent.exists() and parent.is_symlink():
                raise RuntimeError('Recovery output parent must not be a symlink')
            parent = parent.parent
    return root, artifacts, dist


def require_context():
    if os.environ.get('GITHUB_REPOSITORY') != REPOSITORY:
        raise RuntimeError('Unexpected repository')
    if os.environ.get('GITHUB_REF') != RECOVERY_REF:
        raise RuntimeError('Unexpected recovery ref')
    if os.environ.get('GITHUB_RUN_ATTEMPT') != '1':
        raise RuntimeError('Only the first recovery run may change the Release')
    event = json.loads(pathlib.Path(os.environ['GITHUB_EVENT_PATH']).read_text(encoding='utf-8'))
    before = event.get('before')
    if before not in ('0' * 40, INITIAL_RECOVERY_COMMIT) or event.get('after') != os.environ.get('GITHUB_SHA') or event.get('deleted') is not False:
        raise RuntimeError('Unexpected beta33 recovery branch push')
    if event.get('created') is not (before == '0' * 40):
        raise RuntimeError('Unexpected beta33 recovery branch creation state')
    if os.environ.get('GITHUB_ACTOR', '').lower() != 'eitan-s-23':
        raise RuntimeError('Unexpected GitHub actor for the authorized recovery')
    parents = subprocess.check_output(['git', 'rev-list', '--parents', '-n', '1', 'HEAD'], text=True).split()
    expected_parent = SOURCE_SHA if before == '0' * 40 else INITIAL_RECOVERY_COMMIT
    if len(parents) != 2 or parents[1] != expected_parent:
        raise RuntimeError('Recovery commit must follow the verified source or the single failed attempt')
    changed = set(subprocess.check_output(['git', 'diff', '--name-only', SOURCE_SHA, 'HEAD'], text=True).splitlines())
    allowed = {'.github/workflows/recover-beta33-release.yml', '.github/recover-beta33-release.py'}
    if changed != allowed:
        raise RuntimeError('Recovery commit may contain only the pinned workflow and recovery script')


class GitHub:
    def __init__(self):
        token = os.environ.get('GH_TOKEN', '')
        if not token:
            raise RuntimeError('Actions token is unavailable')
        self.headers = {
            'Authorization': 'Bearer ' + token,
            'User-Agent': 'cc-connect-beta33-release-recovery',
            'Accept': 'application/vnd.github+json',
            'X-GitHub-Api-Version': '2022-11-28',
        }
        self.opener = urllib.request.build_opener(SafeRedirect())

    def request(self, url, method='GET', body=None, content_type='application/json', accept=None):
        headers = dict(self.headers)
        headers['Content-Type'] = content_type
        if accept:
            headers['Accept'] = accept
        data = body if isinstance(body, bytes) else (json.dumps(body).encode() if body is not None else None)
        request = urllib.request.Request(url, headers=headers, data=data, method=method)
        with self.opener.open(request, timeout=120) as response:
            raw = response.read((100 << 20) + 1)
            if len(raw) > 100 << 20:
                raise RuntimeError('GitHub response exceeds size limit')
            if not raw:
                return None
            if 'application/json' in response.headers.get('Content-Type', ''):
                return json.loads(raw)
            return raw

    def api(self, endpoint, method='GET', body=None, accept=None):
        return self.request('https://api.github.com/repos/' + REPOSITORY + '/' + endpoint, method, body, accept=accept)


def validate_source(github):
    run = github.api('actions/runs/' + str(SOURCE_RUN))
    if (run.get('head_sha') != SOURCE_SHA or run.get('head_branch') != TAG or
            run.get('event') != 'push' or run.get('status') != 'completed' or
            run.get('conclusion') != 'failure'):
        raise RuntimeError('Original run identity or expected failed state changed')

    jobs = github.api('actions/runs/' + str(SOURCE_RUN) + '/jobs?per_page=100').get('jobs', [])
    by_name = {job['name']: job for job in jobs}
    if set(by_name) != EXPECTED_JOBS | {'release'} or any(by_name[name].get('conclusion') != 'success' for name in EXPECTED_JOBS):
        raise RuntimeError('Original verification, Windows checks or a platform build did not pass')
    release_job = by_name['release']
    if release_job.get('conclusion') != 'failure':
        raise RuntimeError('Original release failure is not the expected publication failure')
    log = github.api('actions/jobs/' + str(release_job['id']) + '/logs')
    log_text = log.decode('utf-8', errors='replace') if isinstance(log, bytes) else str(log)
    expected_failure = 'Existing release is incomplete or has unexpected assets; nothing overwritten'
    if expected_failure not in log_text:
        raise RuntimeError('Original run did not fail on the approved incomplete-asset guard')

    artifacts = github.api('actions/runs/' + str(SOURCE_RUN) + '/artifacts?per_page=100').get('artifacts', [])
    by_artifact = {artifact['name']: artifact for artifact in artifacts}
    for _, _, name in PLATFORMS:
        artifact = by_artifact.get(name)
        if not artifact or artifact.get('expired') or artifact.get('workflow_run', {}).get('id') != SOURCE_RUN:
            raise RuntimeError('An original platform artifact is unavailable or expired: ' + name)

    encoded_tag = urllib.parse.quote(TAG, safe='')
    ref = github.api('git/ref/tags/' + encoded_tag)
    obj = ref['object']
    if obj['type'] == 'tag':
        obj = github.api('git/tags/' + obj['sha'])['object']
    if obj.get('type') != 'commit' or obj.get('sha') != SOURCE_SHA:
        raise RuntimeError('Release tag no longer points to the verified source commit')


def release_for_tag(github):
    found = []
    for page in range(1, 11):
        releases = github.api('releases?per_page=100&page=' + str(page))
        found.extend(release for release in releases if release.get('tag_name') == TAG)
        if len(found) > 1:
            raise RuntimeError('Multiple Releases use beta33 tag; nothing changed')
        if len(releases) < 100:
            break
    else:
        raise RuntimeError('Release listing exceeded bounded pagination')
    if len(found) != 1:
        raise RuntimeError('Expected existing beta33 draft was not found; no Release created')
    release = github.api('releases/' + str(found[0]['id']))
    if release.get('tag_name') != TAG or not release.get('draft') or not release.get('prerelease'):
        raise RuntimeError('The exact beta33 prerelease draft is not in the expected state')
    return release


def collect_artifacts(artifacts_root, dist):
    version = TAG.removeprefix('fork-')
    expected_assets = {}
    for os_name, arch, artifact_name in PLATFORMS:
        directory = artifacts_root / (os_name + '-' + arch)
        if directory.is_symlink() or not directory.is_dir():
            raise RuntimeError('Missing original Actions artifact directory: ' + artifact_name)
        archives = [entry for entry in directory.iterdir() if entry.is_file() and entry.name.endswith(('.tar.gz', '.zip'))]
        suffix = '.zip' if os_name == 'windows' else '.tar.gz'
        expected_name = 'cc-connect-' + version + '-' + os_name + '-' + arch + suffix
        if len(archives) != 1 or archives[0].name != expected_name:
            raise RuntimeError('Unexpected archive inventory in original artifact: ' + artifact_name)

        manifest = directory / 'checksums.txt'
        if not manifest.is_file():
            raise RuntimeError('Original per-platform checksum manifest is missing: ' + artifact_name)
        digest = hashlib.sha256(archives[0].read_bytes()).hexdigest()
        rows = manifest.read_text(encoding='utf-8').splitlines()
        if rows != [digest + '  ' + expected_name]:
            raise RuntimeError('Original platform artifact checksum does not match: ' + artifact_name)
        target = dist / expected_name
        target.write_bytes(archives[0].read_bytes())
        expected_assets[expected_name] = (target.stat().st_size, digest)

    checksums = dist / 'checksums.txt'
    checksums.write_text(''.join(digest + '  ' + name + '\n' for name, (_, digest) in sorted(expected_assets.items())), encoding='ascii')
    expected_assets['checksums.txt'] = (checksums.stat().st_size, hashlib.sha256(checksums.read_bytes()).hexdigest())
    if len(expected_assets) != 7:
        raise RuntimeError('Expected six original archives and one combined manifest')
    return expected_assets


def upload_url(release):
    template = release.get('upload_url', '')
    if not template.startswith('https://uploads.github.com/repos/' + REPOSITORY + '/releases/' + str(release['id']) + '/assets'):
        raise RuntimeError('Unexpected Release upload endpoint')
    return template.split('{', 1)[0]


def verify_assets(github, release, expected, download):
    current = github.api('releases/' + str(release['id']))
    assets = current.get('assets', [])
    if len(assets) != len(expected) or {asset['name'] for asset in assets} != set(expected):
        raise RuntimeError('Release asset names are incomplete or unexpected')
    for asset in assets:
        size, digest = expected[asset['name']]
        if asset.get('state') != 'uploaded' or asset.get('size') != size:
            raise RuntimeError('Release asset size/state differs: ' + asset['name'])
        remote_digest = asset.get('digest')
        if remote_digest and remote_digest != 'sha256:' + digest:
            raise RuntimeError('Release asset digest differs: ' + asset['name'])
        if download:
            body = github.api('releases/assets/' + str(asset['id']), accept='application/octet-stream')
            if len(body) != size or hashlib.sha256(body).hexdigest() != digest:
                raise RuntimeError('Downloaded Release asset checksum differs: ' + asset['name'])
    return current


def publish(github, root, artifacts_root, dist):
    require_context()
    validate_source(github)
    release = release_for_tag(github)
    expected = collect_artifacts(artifacts_root, dist)
    release_id = release['id']

    deleted = []
    for asset in release.get('assets', []):
        github.api('releases/assets/' + str(asset['id']), method='DELETE')
        deleted.append(asset['name'])
    current = github.api('releases/' + str(release_id))
    if current.get('assets'):
        raise RuntimeError('Beta33 draft changed during authorized asset replacement')

    endpoint = upload_url(current)
    for name, (size, digest) in sorted(expected.items()):
        body = (dist / name).read_bytes()
        if len(body) != size or hashlib.sha256(body).hexdigest() != digest:
            raise RuntimeError('Local recovery artifact changed before upload: ' + name)
        url = endpoint + '?name=' + urllib.parse.quote(name, safe='')
        github.request(url, method='POST', body=body, content_type='application/octet-stream')

    current = verify_assets(github, release, expected, True)
    if current.get('draft') is not True or current.get('prerelease') is not True or current.get('tag_name') != TAG:
        raise RuntimeError('Release state changed before publication')
    published = github.api('releases/' + str(release_id), method='PATCH', body={'draft': False})
    if published.get('id') != release_id or published.get('tag_name') != TAG or published.get('draft') or not published.get('prerelease'):
        raise RuntimeError('Published Release identity/state did not verify')
    verify_assets(github, published, expected, True)
    print(json.dumps({
        'tag': TAG,
        'source_commit': SOURCE_SHA,
        'source_run': SOURCE_RUN,
        'release_id': release_id,
        'original_publication_failure': expected_failure,
        'published': True,
        'verified_assets': 7,
        'overwritten_assets': deleted,
    }, sort_keys=True))


def main():
    mode = os.environ.get('RECOVERY_MODE', '')
    if len(os.sys.argv) > 1:
        mode = os.sys.argv[1]
    if mode not in ('preflight', 'publish'):
        raise RuntimeError('Expected preflight or publish mode')
    root, artifacts, dist = workspace_paths()
    if mode == 'preflight':
        require_context()
        for directory in (artifacts, dist, *(artifacts / (os_name + '-' + arch) for os_name, arch, _ in PLATFORMS)):
            directory.mkdir(parents=True, exist_ok=True)
        print('beta33 recovery paths are inside GITHUB_WORKSPACE')
        return
    if pathlib.Path.cwd().resolve(strict=True) != root:
        raise RuntimeError('Recovery must execute from GITHUB_WORKSPACE')
    github = GitHub()
    publish(github, root, artifacts, dist)


if __name__ == '__main__':
    main()
