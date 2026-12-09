import hashlib
import json
import os
import pathlib
import subprocess
import time
import urllib.error
import urllib.parse
import urllib.request


class AssetRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        target = urllib.parse.urlparse(newurl)
        if target.scheme != 'https':
            raise RuntimeError('Release asset redirect must use HTTPS')
        redirected = super().redirect_request(req, fp, code, msg, headers, newurl)
        if target.netloc != urllib.parse.urlparse(req.full_url).netloc:
            redirected.remove_header('Authorization')
        return redirected


class Publisher:
    def __init__(self, repository, tag, expected, token):
        self.repository, self.tag, self.expected = repository, tag, expected
        self.headers = {'Authorization': 'Bearer ' + token, 'User-Agent': 'cc-connect-release', 'Accept': 'application/vnd.github+json'}
        self.opener = urllib.request.build_opener(AssetRedirect())

    def request(self, endpoint, data=None, binary=False):
        headers = {**self.headers, 'Accept': 'application/octet-stream' if binary else 'application/vnd.github+json'}
        if data is not None:
            headers['Content-Type'] = 'application/json'
        req = urllib.request.Request('https://api.github.com/repos/' + self.repository + '/' + endpoint, headers=headers, data=None if data is None else json.dumps(data).encode(), method='GET' if data is None else 'PATCH')
        with self.opener.open(req, timeout=45) as response:
            value = response.read((100 << 20) + 1)
        if len(value) > 100 << 20:
            raise RuntimeError('Release API response exceeds limit')
        return value if binary else json.loads(value)

    def lookup(self):
        try:
            return self.request('releases/tags/' + urllib.parse.quote(self.tag, safe=''))
        except urllib.error.HTTPError as error:
            if error.code != 404:
                raise
        # The tag endpoint exposes published releases. Authenticated listing
        # also exposes drafts, including a successful create with a lost reply.
        matches = {}
        for page in range(1, 11):
            releases = self.request('releases?per_page=100&page=' + str(page))
            for release in releases:
                if release['tag_name'] == self.tag:
                    matches[release['id']] = release
            if len(matches) > 1:
                raise RuntimeError('Multiple releases use this tag; nothing created or published')
            if len(releases) < 100:
                if not matches:
                    return None
                release = self.request('releases/' + str(next(iter(matches))))
                if release['tag_name'] != self.tag:
                    raise RuntimeError('Release tag changed during draft discovery')
                return release
        raise RuntimeError('Release listing exceeded ten pages; absence is not established')

    def verify(self, release, download):
        if release['tag_name'] != self.tag or not release['prerelease']:
            raise RuntimeError('Release tag or channel mismatch')
        assets = release['assets']
        if len(assets) != 7 or {a['name'] for a in assets} != set(self.expected):
            raise RuntimeError('Existing release is incomplete or has unexpected assets; nothing overwritten')
        for asset in assets:
            size, digest = self.expected[asset['name']]
            if asset['state'] != 'uploaded' or asset['size'] != size or asset['digest'] != 'sha256:' + digest:
                raise RuntimeError('Existing asset differs from this Actions build; nothing overwritten')
            if download:
                body = self.request('releases/assets/' + str(asset['id']), binary=True)
                if len(body) != size or hashlib.sha256(body).hexdigest() != digest:
                    raise RuntimeError('Existing release asset byte verification failed')

    def publish_verified(self, release, pause=time.sleep):
        self.verify(release, True)
        endpoint = 'releases/' + str(release['id'])
        for attempt in range(3):
            if not release['draft']:
                return release
            try:
                self.request(endpoint, {'draft': False})
            except urllib.error.HTTPError as error:
                if error.code not in [429, 500, 502, 503, 504]:
                    raise
                print('Publish returned HTTP', error.code, 'attempt', attempt + 1)
            except (TimeoutError, urllib.error.URLError):
                print('Publication result uncertain; checking the same release ID.')
            current = self.request(endpoint)
            if current['id'] != release['id']:
                raise RuntimeError('Release identity changed during publication')
            self.verify(current, False)
            release = current
            if release['draft'] and attempt < 2:
                pause(10)
        if release['draft']:
            raise RuntimeError('Publication still pending after three attempts; exact draft retained')
        return release


def main():
    root = pathlib.Path(os.environ['GITHUB_WORKSPACE']).resolve()
    if pathlib.Path.cwd().resolve() != root:
        raise RuntimeError('Release must run in its checked-out source directory')
    repository, tag = os.environ['GITHUB_REPOSITORY'], os.environ['RELEASE_TAG']
    exact_tag = subprocess.check_output(['git', 'describe', '--tags', '--exact-match', 'HEAD'], text=True).strip()
    if repository != 'Eitan-S-23/cc-connect' or not tag.startswith('fork-v') or exact_tag != tag:
        raise RuntimeError('Exact authorized release tag required')
    notes = root / 'docs/releases' / (tag.removeprefix('fork-') + '.md')
    artifacts = sorted((root / 'dist').iterdir())
    if not notes.is_file() or len(artifacts) != 7 or any(not p.is_file() or not p.resolve().is_relative_to(root) for p in artifacts):
        raise RuntimeError('Expected notes and seven project-local build artifacts')
    expected = {p.name: (p.stat().st_size, hashlib.sha256(p.read_bytes()).hexdigest()) for p in artifacts}
    if 'checksums.txt' not in expected:
        raise RuntimeError('Build checksum manifest missing')
    publisher = Publisher(repository, tag, expected, os.environ['GH_TOKEN'])
    release = publisher.lookup()
    if release is None:
        # A lost response may still leave the exact draft. Never retry creation
        # blindly or replace attachments: inspect and verify what now exists.
        result = subprocess.run(['gh', 'release', 'create', tag, *map(str, artifacts), '--repo', repository, '--title', tag, '--notes-file', str(notes), '--verify-tag', '--prerelease', '--draft'], check=False)
        release = publisher.lookup()
        if release is None:
            raise RuntimeError('Release creation did not leave a verifiable draft: exit ' + str(result.returncode))
    published = publisher.publish_verified(release)
    print(json.dumps({'release_id': published['id'], 'tag': tag, 'draft': False, 'verified_assets': 7, 'assets_replaced': False}))


if __name__ == '__main__':
    main()
