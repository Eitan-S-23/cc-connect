"""Record exact Go test outcomes from an Actions-owned project-local log."""
import collections
import json
import pathlib
import sys

path = pathlib.Path(sys.argv[1])
if not path.exists():
    print("::notice::Full test log is absent; full suite was not completed.")
    sys.exit(0)
counts = collections.Counter()
skipped, failed = [], []
unfinished = set()
for line in path.read_text(encoding="utf-8-sig", errors="replace").splitlines():
    try:
        event = json.loads(line)
    except (ValueError, TypeError):
        continue
    action = event.get("Action")
    name = event.get("Package", "") + "/" + event.get("Test", "[package]")
    if action == "run":
        unfinished.add(name)
    if action not in ("pass", "fail", "skip"):
        continue
    unfinished.discard(name)
    counts[("tests_" if event.get("Test") else "packages_") + action] += 1
    if action == "skip":
        skipped.append(name)
    if action == "fail":
        failed.append(name)
summary = {"counts": dict(counts), "skipped": skipped, "failed": failed, "unfinished": sorted(unfinished)}
path.with_suffix(".summary.json").write_text(json.dumps(summary, indent=2), encoding="utf-8")
print("::notice title=Go test counts::" + json.dumps({"source": path.name, "counts": summary["counts"]}))
# GitHub truncates long annotations. Keep every name available in small pages;
# the artifact above remains the complete machine-readable record.
for category in ("failed", "unfinished", "skipped"):
    for offset in range(0, len(summary[category]), 10):
        page = {"source": path.name, "category": category, "offset": offset, "items": summary[category][offset:offset + 10]}
        print("::notice title=Go test details::" + json.dumps(page).replace("%", "%25"))
