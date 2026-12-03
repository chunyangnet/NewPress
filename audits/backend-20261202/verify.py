"""Check the audit against the source checkout. Requires only Python 3."""

import argparse
from collections import Counter
from hashlib import sha256
import json
import math
from pathlib import Path
import re
import sys

AUDIT = Path(__file__).resolve().parent
ROOT = AUDIT.parents[1]


def read(name):
    return json.loads((AUDIT / name).read_text(encoding="utf-8"))


def require(condition, message):
    if not condition:
        raise ValueError(message)


def check_source(name, expected):
    path = (ROOT / name).resolve()
    require(path.is_relative_to(ROOT) and path.is_file(), f"Missing source: {name}")
    require(sha256(path.read_bytes()).hexdigest() == expected, f"Digest mismatch: {name}")


def paths_under(folders, pattern):
    return {
        path.relative_to(ROOT).as_posix()
        for folder in folders
        for path in (ROOT / folder).rglob(pattern)
        if path.is_file()
    }


def verify(include_raw):
    ledger = read("files.json")
    entries = ledger["files"]
    tests = read("tests.json")["files"]
    sources = {entry["path"]: entry["sha256"] for entry in entries + tests}
    require(len(sources) == len(entries) + len(tests), "Duplicate file entry")
    for name, expected in sources.items():
        check_source(name, expected)

    regions = ("cmd", "internal", "migrations", "scripts")
    reviewed = {entry["path"] for entry in entries if entry["review"] == "full"}
    go_files = {name for name in paths_under(regions, "*.go") if not name.endswith("_test.go")}
    services = {"scripts/device_mockup_network.mjs", "scripts/device_mockup_server.mjs"}
    require(go_files | services == reviewed, "First-party implementation inventory has changed")
    require(paths_under((*regions, "tests"), "*_test.go") == {row["path"] for row in tests}, "Test inventory has changed")
    require(len(reviewed) == ledger["summary"]["currentFullPaths"], "Full-file count mismatch")
    for entry in entries:
        if entry["path"] in reviewed:
            require(any(r["depth"] == "full" and r["sha256"] == entry["sha256"] for r in entry["reviews"]), entry["path"])

    migrations = read("migrations.json")["migrations"]
    require(paths_under(("migrations",), "*.sql") == {r["path"] for r in migrations}, "Migration inventory has changed")
    require(all(sources[r["path"]] == r["sha256"] for r in migrations), "Migration digest mismatch")

    verification = read("verification.json")
    http = verification["httpByName"]
    outcomes = Counter(test["action"] for test in http["names"].values())
    require(len(http["names"]) == http["manifest"] and outcomes == http["outcomes"], "HTTP name or outcome counts differ")
    static = read("static-findings.json")
    changes = verification["additionalChecks"]["testSourceChangesAfterStaticBuild"]
    for name, values in changes.items():
        require(name.endswith("_test.go") and sources[name] == values["deliverySha256"], name)
    for row in static["gosec"]["rows"] + static["staticcheck"]["rows"]:
        name = row["file"]
        expected = changes[name]["staticRunSha256"] if name in changes else sources[name]
        require(row["sha256"] == expected, f"Diagnostic source mismatch: {name}")
    require(static["gosec"]["stats"]["found"] == len(static["gosec"]["rows"]), "gosec count mismatch")
    require(static["staticcheck"]["counts"]["windows"] == len(static["staticcheck"]["rows"]), "Staticcheck count mismatch")

    raw = verification["evidenceSHA256"]
    cases = read("regressions.json")["cases"]
    case_ids = {case["id"] for case in cases}
    require(len(case_ids) == len(cases), "Repeated regression id")
    for case in cases:
        require(all(name in sources for name in case["sourceFiles"]), case["id"])
        for observed in case["observations"]:
            path = observed["localArtifact"]
            if path in raw:
                require(observed["sha256"] == raw[path], f"Contradictory raw evidence: {path}")
            if include_raw:
                check_source(path, observed["sha256"])
    if include_raw:
        for name, expected in raw.items():
            check_source(name, expected)
        for result in http["names"].values():
            require((ROOT / result["source"]).is_file(), result["source"])
    comparisons = read("comparisons.json")["references"]
    for item in comparisons:
        require(all(re.search(r"/blob/[a-f0-9]{40}/", url) for url in item["fixedSources"]), item["project"])
        require("regression" not in item or item["regression"] in case_ids, item["project"])

    performance = read("performance.json")
    for sample in performance["httpSample"]["samples"]:
        require(sample["requests"] == len(sample["rows"]), "Incomplete HTTP timing sample")
        for route, summary in sample["byRoute"].items():
            times = sorted(row["ms"] for row in sample["rows"] if row["route"] == route)
            require(summary["n"] == len(times) and times[math.ceil(0.95 * len(times)) - 1] == summary["p95ms"], route)
    for name in re.findall(r"\[[^\]]+\]\(([^)]+)\)", (AUDIT / "README.md").read_text(encoding="utf-8")):
        if "://" not in name:
            require((AUDIT / name).is_file(), f"Broken report link: {name}")
    return (f"{len(entries)} registered paths, {len(reviewed)} full-file reviews, "
            f"{len(tests)} test files, {len(migrations)} migrations, {http['manifest']} named HTTP outcomes, "
            f"{len(cases)} regression groups, {len(comparisons)} upstream comparisons"
            + (f", {len(raw)} raw evidence fingerprints" if include_raw else ""))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--raw-evidence", action="store_true", help="also check the original local output/ files")
    try:
        print(verify(parser.parse_args().raw_evidence))
    except (OSError, KeyError, ValueError) as error:
        sys.exit(str(error))
