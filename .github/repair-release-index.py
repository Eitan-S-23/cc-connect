"""One-off repair of a published release missing from GitHub's REST list."""

import json
import os
from pathlib import Path
import subprocess
import sys
import time
import urllib.error
import urllib.request


REPOSITORY = "Eitan-S-23/cc-connect"
TAG = "fork-v1.5.1-beta.13+provider-transfer.1"
SOURCE = "d1e03897b32b8d93963227d99af0c330e3bc2a3e"
RELEASE_ID = 466611328
ROUTE = f"/releases/{RELEASE_ID}"
EVIDENCE = Path(".cache/release-index-repair")
BASE = f"https://api.github.com/repos/{REPOSITORY}"


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def request(route, body=None, authenticated=True):
    headers = {
        "Accept": "application/vnd.github+json",
        "X-GitHub-Api-Version": "2022-11-28",
        "User-Agent": "cc-connect-release-discovery-repair",
        "Cache-Control": "no-cache",
    }
    if authenticated:
        headers["Authorization"] = "Bearer " + os.environ["GH_TOKEN"]
    if body is not None:
        headers["Content-Type"] = "application/json"
    req = urllib.request.Request(
        BASE + route,
        headers=headers,
        data=json.dumps(body).encode() if body is not None else None,
        method="PATCH" if body is not None else "GET",
    )
    try:
        with urllib.request.urlopen(req, timeout=30) as response:
            return json.load(response)
    except urllib.error.HTTPError as error:
        raise RuntimeError(f"GitHub {route}: HTTP {error.code}") from None


def record(name, value):
    EVIDENCE.mkdir(parents=True, exist_ok=True)
    (EVIDENCE / name).write_text(json.dumps(value, indent=2) + "\n")


def assets(release):
    return sorted(
        (item["id"], item["name"], item["size"], item.get("digest"))
        for item in release["assets"]
    )


def verify():
    require(os.environ["GITHUB_REPOSITORY"] == REPOSITORY, "Wrong repository")
    require(os.environ["RELEASE_TAG"] == TAG, "Wrong release tag")
    commit = subprocess.check_output(
        ["git", "rev-parse", TAG + "^{commit}"], text=True
    ).strip()
    require(commit == SOURCE, "Release tag no longer matches verified source")
    for run_id, expected_jobs in ((46926091849, 5), (46926144264, 9)):
        run = request(f"/actions/runs/{run_id}")
        jobs = request(f"/actions/runs/{run_id}/jobs?per_page=100")["jobs"]
        require(run["head_sha"] == SOURCE, "CI verified another source commit")
        require(run["conclusion"] == "success", "Original CI did not succeed")
        require(len(jobs) == expected_jobs, "Original CI job inventory changed")
        require(all(j["conclusion"] == "success" for j in jobs), "CI job failed or skipped")
        record(f"ci-{run_id}.json", {"run": run, "jobs": jobs})
    release = request(ROUTE)
    require(release["tag_name"] == TAG, "Release ID points to another tag")
    require(not release["draft"] and release["published_at"], "Release is not published")
    require(release["prerelease"], "Unexpected release channel")
    require(release["author"]["login"] == "github-actions[bot]", "Release is not from Actions")
    expected = {"checksums.txt"}
    for platform in ("linux", "darwin", "windows"):
        for architecture in ("amd64", "arm64"):
            suffix = "zip" if platform == "windows" else "tar.gz"
            expected.add(f"cc-connect-{TAG.removeprefix('fork-')}-{platform}-{architecture}.{suffix}")
    require(len(release["assets"]) == 7, "Release asset count changed")
    require({a["name"] for a in release["assets"]} == expected, "Release assets are incomplete")
    require(all(a["size"] > 0 and a["state"] == "uploaded" for a in release["assets"]), "Invalid asset")
    record("before.json", release)
    print(f"Verified original CI, source {SOURCE}, and seven existing Actions assets", flush=True)


def republish():
    original = json.loads((EVIDENCE / "before.json").read_text())
    current = request(ROUTE)
    require(assets(current) == assets(original), "Assets changed before repair")
    require(current["tag_name"] == TAG and not current["draft"], "Release state changed")
    listed = request("/releases?per_page=100", authenticated=False)
    record("list-before.json", listed)
    if any(r["id"] == RELEASE_ID and not r["draft"] for r in listed):
        print("Release is already discoverable; no state change needed", flush=True)
        return
    try:
        draft = request(ROUTE, {"draft": True})
        require(draft["draft"], "GitHub did not return a draft state")
        print("Existing release is briefly a draft; publishing it again now", flush=True)
    finally:
        # Restore publication even if GitHub processed the first PATCH but its
        # response was lost. A second workflow step also enforces this state.
        published = request(ROUTE, {"draft": False})
        require(not published["draft"], "GitHub did not restore publication")
        record("republished.json", published)


def ensure_published():
    original = json.loads((EVIDENCE / "before.json").read_text())
    current = request(ROUTE)
    if current["draft"]:
        current = request(ROUTE, {"draft": False})
    require(not current["draft"] and current["published_at"], "Release remains unpublished")
    require(current["tag_name"] == TAG, "Release tag changed")
    require(current["prerelease"] == original["prerelease"], "Release channel changed")
    require(assets(current) == assets(original), "Original release assets changed")
    record("after.json", current)
    print("Release is published with the same seven asset IDs, sizes and digests", flush=True)


def discover():
    for attempt in range(8):
        releases = request("/releases?per_page=100", authenticated=False)
        record("list-after.json", releases)
        found = next((r for r in releases if r["id"] == RELEASE_ID), None)
        if found and not found["draft"] and found["tag_name"] == TAG:
            print(f"Public updater list now contains {TAG}", flush=True)
            return
        print(f"Release is still missing from updater list (attempt {attempt + 1}/8)", flush=True)
        if attempt < 7:
            time.sleep(15)
    raise RuntimeError("Published release remains absent from the public updater list")


if __name__ == "__main__":
    {"verify": verify, "republish": republish, "ensure-published": ensure_published,
     "discover": discover}[sys.argv[1]]()
