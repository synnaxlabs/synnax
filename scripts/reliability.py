#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# /// script
# dependencies = ["boto3"]
# ///

"""Builds the reliability page data from a CI, Nightly, or Release run and uploads it.

Usage: uv run scripts/reliability.py <run-url> --version 0.59.0 [--out path]
    [--hitl <run-url>] [--manual-pass <skip reason>]...
    [--manual-note <why they were run by hand>]

The data goes to DigitalOcean Spaces under the release's train, as in
docs/reliability/0.61/run.json, where the docs build reads it; redeploy the docs to
publish it. --out writes it to a local file instead. Uploading needs DO_SPACES_KEY
and DO_SPACES_SECRET in the environment.

Integration results come from the run's `test-results-*` artifacts. --hitl adds the
tests of a Test - HITL run, which ran on real hardware. It must have tested the same
shipped code and integration tests. Unit suites write no per-test report yet, so their
tests are enumerated from source at the run's commit and take their job's conclusion.
"""

import argparse
import ast
import json
import os
import re
import subprocess
import sys
import tempfile
from dataclasses import dataclass
from pathlib import Path
from typing import Any

REPO = "synnaxlabs/synnax"
ROOT = Path(__file__).resolve().parent.parent
SPACES_ENDPOINT = "https://nyc3.digitaloceanspaces.com"
SPACES_BUCKET = "synnax"
# Each train's data has its own key, so a docs branch keeps reading the data its page
# code understands.
SPACES_KEY = "docs/reliability/{train}/run.json"

PRODUCTS = [
    ("core", "Core"),
    ("console", "Console"),
    ("driver", "Driver"),
    ("arc", "Arc"),
    ("clients", "Client libraries"),
    ("toolchain", "Toolchain"),
]

# CI job key -> (product, language, source directories).
JOBS: dict[str, tuple[str, str, list[str]]] = {
    "core": ("core", "go", ["core"]),
    "cesium": ("core", "go", ["cesium"]),
    # Runs of older commits, such as on a release branch, still have an Aspen job.
    "aspen": ("core", "go", ["aspen"]),
    "gorp": ("core", "go", ["gorp"]),
    "x-go": ("core", "go", ["x/go"]),
    "freighter-go": ("core", "go", ["freighter/go"]),
    "freighter-integration": ("core", "go", ["freighter/integration"]),
    "alamos-go": ("core", "go", ["alamos/go"]),
    "arc-go": ("arc", "go", ["arc/go"]),
    "arc-cpp": ("arc", "cpp", ["arc/cpp"]),
    "arc-ts": ("arc", "ts", ["arc/ts"]),
    "driver": ("driver", "cpp", ["driver"]),
    "x-cpp": ("driver", "cpp", ["x/cpp"]),
    "freighter-cpp": ("driver", "cpp", ["freighter/cpp"]),
    "soem": ("driver", "cpp", ["vendor/soem"]),
    "console": ("console", "ts", ["console"]),
    "pluto": ("console", "ts", ["pluto"]),
    "lyra": ("console", "ts", ["lyra"]),
    "drift": ("console", "ts", ["drift"]),
    "x-ts": ("console", "ts", ["x/ts"]),
    "alamos-ts": ("console", "ts", ["alamos/ts"]),
    "client-ts": ("clients", "ts", ["client/ts"]),
    "client-py": ("clients", "py", ["client/py"]),
    "client-cpp": ("clients", "cpp", ["client/cpp", "client/clib"]),
    "freighter-ts": ("clients", "ts", ["freighter/ts"]),
    "freighter-py": ("clients", "py", ["freighter/py"]),
    "x-py": ("clients", "py", ["x/py"]),
    "alamos-py": ("clients", "py", ["alamos/py"]),
    "oracle": ("toolchain", "go", ["oracle"]),
    "docs": ("toolchain", "ts", ["site/docs"]),
    "vite-plugin": ("toolchain", "ts", ["configs/vite"]),
    "eslint-config": ("toolchain", "ts", ["configs/eslint"]),
    "stylelint-config": ("toolchain", "ts", ["configs/stylelint"]),
    "scripts": ("toolchain", "py", ["scripts"]),
    "runners": ("toolchain", "py", ["scripts/runners"]),
    "ci-scripts": ("toolchain", "py", [".github/scripts"]),
}

# CI test jobs left off the page: lint and schema checks, websites outside the release,
# grammar snapshots that declare no named tests, and sanitizer and oldest-dependency
# reruns of listed tests.
UNLISTED = {
    "alamos-py-lowest",
    "client-py-lowest",
    "driver-tsan",
    "freighter-py-lowest",
    "x-py-lowest",
    "foundation",
    "lint-integration",
    "oracle-language",
    "portal",
    "protobuf",
    "site-common",
    "studio",
    "www",
}

# CI job name -> job key, for the JOBS and UNLISTED jobs. A run of a ci.yaml from before
# the jobs had names, such as on a release branch, names each job by its key.
KEYS = {
    "Alamos (Go)": "alamos-go",
    "Alamos (Python)": "alamos-py",
    "Alamos (Python, lowest)": "alamos-py-lowest",
    "Alamos (TypeScript)": "alamos-ts",
    "Arc (C++)": "arc-cpp",
    "Arc (Go)": "arc-go",
    "Arc (TypeScript)": "arc-ts",
    "C++ client": "client-cpp",
    "CI scripts": "ci-scripts",
    "Cesium": "cesium",
    "Console": "console",
    "Core": "core",
    "Docs": "docs",
    "Drift": "drift",
    "Driver": "driver",
    "Driver (TSan)": "driver-tsan",
    "ESLint config": "eslint-config",
    "Foundation": "foundation",
    "Freighter (C++)": "freighter-cpp",
    "Freighter (Go)": "freighter-go",
    "Freighter (Python)": "freighter-py",
    "Freighter (Python, lowest)": "freighter-py-lowest",
    "Freighter (TypeScript)": "freighter-ts",
    "Freighter (integration)": "freighter-integration",
    "Gorp": "gorp",
    "Integration lint": "lint-integration",
    "Lyra": "lyra",
    "Oracle": "oracle",
    "Oracle language": "oracle-language",
    "Pluto": "pluto",
    "Portal": "portal",
    "Protobuf": "protobuf",
    "Python client": "client-py",
    "Python client (lowest)": "client-py-lowest",
    "Runners": "runners",
    "SOEM": "soem",
    "Scripts": "scripts",
    "Site common": "site-common",
    "Studio": "studio",
    "Stylelint config": "stylelint-config",
    "TypeScript client": "client-ts",
    "Vite plugin": "vite-plugin",
    "Website": "www",
    "X (C++)": "x-cpp",
    "X (Go)": "x-go",
    "X (Python)": "x-py",
    "X (Python, lowest)": "x-py-lowest",
    "X (TypeScript)": "x-ts",
}

# Integration matrix target -> product.
TARGETS = {"console": "console", "driver": "driver", "arc": "arc"}

# The hardware run's test job, on the Windows station that holds the hardware.
HITL_JOB = "Test (synnax-server-1)"
HITL_OS = "windows"
HITL_ARTIFACT = "test-results-hitl"
# The test conductor runs of the job, one per test tier.
HITL_RUNS = {"tc_hitl", "tc_hitl_perf"}

# Folders that hold no shipped code, besides the Toolchain JOBS folders.
UNSHIPPED = ["site", "studio", "docs", ".github"]

# language -> (pathspec globs, declaration pattern). The first group is the name.
LANGS = {
    "go": (["*_test.go"], r"^\s*(?:It|Entry)\(\s*(?:\"((?:[^\"\\]|\\.)*)\")?"),
    "ts": (
        ["*.spec.ts", "*.spec.tsx", "*.test.ts", "*.test.tsx"],
        r"^\s*(?:it|test)(?:\.each\(.*?\))?\(\s*(?:[\"'`](.*?)[\"'`])?",
    ),
    "cpp": (["*test*.cpp"], r"^\s*TEST(?:_F|_P)?\(\s*(\w+\s*,\s*\w+)\s*\)"),
    "py": (["test_*.py", "*_test.py"], r"^\s*(?:async\s+)?def\s+(test_\w+)"),
}

FIRST_STRING = re.compile(r"[\"'`]((?:[^\"'`\\]|\\.)+)[\"'`]")

# language -> the framework its unit tests run on.
FRAMEWORKS = {"go": "ginkgo", "ts": "vitest", "cpp": "gtest", "py": "pytest"}


# Runner OS -> what platform.system().lower() returns on it.
PLATFORMS = {"ubuntu": "linux", "windows": "windows", "macos": "darwin"}

TC_STATES = {
    "PASSED": "passed",
    "FLAKY": "flaky",
    "SKIPPED": "skipped",
    "FAILED": "failed",
    "TIMEOUT": "failed",
    "KILLED": "failed",
}

# Matrix jobs append their runner and any shard, as in "Console / Test (ubuntu-latest,
# 1/3)"; single jobs do not. The runner's OS comes from the job's labels either way.
JOB_NAME = re.compile(r"^([^/]+) / Test(?: \(.+\))?$")
# A shard of a suite runs as the job <target>-<index>, as in "console-2".
TC_JOB_NAME = re.compile(r"^[Ii]ntegration / Test \((\w+)\) / ([\w-]+)$")
# test-results-<runner>-<job>, as in test-results-windows-test-bot-console-2.
TC_ARTIFACT = re.compile(
    r"^test-results-(?P<runner>.+)-(?P<job>(?P<target>[a-z]+)(?:-\d+)?)$"
)

CI_WORKFLOW = ".github/workflows/ci.yaml"
# Nightly and Release call CI as a job named "CI", which prefixes its job names.
CALLED_PREFIX = "CI / "


def gh(*args: str) -> str:
    return subprocess.run(
        ["gh", *args], check=True, capture_output=True, text=True
    ).stdout


def os_of(runner: str) -> str:
    for name in ("ubuntu", "windows", "macos"):
        if runner.startswith(name):
            return name
    raise ValueError(f"unknown runner: {runner}")


def ci_jobs(path: str, *, jobs: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Returns the CI jobs in a run of the workflow at path, named as in a CI run."""
    if path == CI_WORKFLOW:
        return jobs
    return [
        {**j, "name": j["name"].removeprefix(CALLED_PREFIX)}
        for j in jobs
        if j["name"].startswith(CALLED_PREFIX)
    ]


def suite_jobs(
    jobs: list[dict[str, Any]],
) -> dict[tuple[str, str], dict[str, Any]]:
    """Maps the job key and OS of each unit suite to the job that reports its result. A
    suite split into shards reports through its first shard that did not succeed."""
    shards: dict[tuple[str, str], list[dict[str, Any]]] = {}
    for job in jobs:
        m = JOB_NAME.match(job["name"])
        if m is None:
            continue
        key = KEYS.get(m.group(1), m.group(1))
        if key in UNLISTED:
            continue
        if key not in JOBS:
            raise ValueError(f"no JOBS or UNLISTED entry for {job['name']}")
        shards.setdefault((key, os_of(job["labels"][0])), []).append(job)
    return {
        k: next((j for j in group if j["conclusion"] != "success"), group[0])
        for k, group in shards.items()
    }


def enumerate_tests(
    root: Path, *, sha: str, lang: str, dirs: list[str]
) -> list[tuple[str, int, str]]:
    """Lists (path, line, name) for each test declared under dirs at sha, leaving out
    the directories of other JOBS entries nested in dirs."""
    globs, pattern = LANGS[lang]
    specs = [f"{d}/**/{g}" for d in dirs for g in globs]
    nested = [
        n
        for _, _, others in JOBS.values()
        for n in others
        if any(n.startswith(f"{d}/") for d in dirs)
    ]
    out = subprocess.run(
        [
            "git",
            "grep",
            "-n",
            "-P",
            "--full-name",
            pattern,
            sha,
            "--",
            *[f":(glob){s}" for s in specs],
            *[f":(exclude){n}" for n in nested],
        ],
        cwd=root,
        capture_output=True,
        text=True,
        check=False,
    )
    # git grep exits 1 when nothing matches.
    if out.returncode not in (0, 1):
        raise RuntimeError(out.stderr)
    regex = re.compile(pattern)
    files: dict[str, list[str]] = {}
    tests = []
    for line in out.stdout.splitlines():
        _, path, lineno, text = line.split(":", 3)
        m = regex.search(text)
        if m is None:
            continue
        name = m.group(1)
        if name is None:
            # The name sits on a following line, as in a wrapped It( or Entry( call.
            if path not in files:
                files[path] = subprocess.run(
                    ["git", "show", f"{sha}:{path}"],
                    cwd=root,
                    check=True,
                    capture_output=True,
                    text=True,
                ).stdout.splitlines()
            after = "\n".join(files[path][int(lineno) : int(lineno) + 3])
            literal = FIRST_STRING.search(after)
            name = literal.group(1) if literal else f"line {lineno}"
        tests.append((path, int(lineno), name))
    return tests


def integration_sources(root: Path, *, sha: str) -> dict[str, str]:
    """Maps each Python file under integration/ at sha, by its path there, to its
    source."""
    paths = [
        p
        for p in subprocess.run(
            ["git", "ls-tree", "-r", "--name-only", sha, "--", "integration"],
            cwd=root,
            check=True,
            capture_output=True,
            text=True,
        ).stdout.splitlines()
        if p.endswith(".py")
    ]
    out = subprocess.run(
        ["git", "cat-file", "--batch"],
        cwd=root,
        input="".join(f"{sha}:{p}\n" for p in paths).encode(),
        check=True,
        capture_output=True,
    ).stdout
    sources = {}
    for path in paths:
        header, out = out.split(b"\n", 1)
        size = int(header.split()[2])
        sources[path.removeprefix("integration/")] = out[:size].decode()
        out = out[size + 1 :]
    return sources


@dataclass(kw_only=True)
class Case:
    """An integration case's class, as read from source."""

    source: str
    tags: list[str]
    # Runner OS -> why the case skips itself there instead of running.
    skipped: dict[str, str]


class Cases:
    """Resolves integration cases to their classes and tags them by ancestry."""

    def __init__(self, sources: dict[str, str]) -> None:
        self.trees = {path: ast.parse(src) for path, src in sources.items()}
        self.configures = {
            p for p, src in sources.items() if ".tasks.configure(" in src
        }

    def _module(self, name: str) -> str | None:
        base = name.replace(".", "/")
        for path in (f"{base}.py", f"{base}/__init__.py"):
            if path in self.trees:
                return path
        return None

    def _find(self, path: str, name: str) -> tuple[str, ast.ClassDef] | None:
        """Finds the class a name refers to in a module, following imports. None
        means a class from outside integration/, such as ABC."""
        body = self.trees[path].body
        for node in body:
            if isinstance(node, ast.ClassDef) and node.name == name:
                return path, node
        for node in body:
            if isinstance(node, ast.ImportFrom) and node.module is not None:
                for alias in node.names:
                    if (alias.asname or alias.name) == name:
                        module = self._module(node.module)
                        return (
                            None if module is None else self._find(module, alias.name)
                        )
        return None

    def _ancestry(self, path: str, cls: ast.ClassDef) -> list[tuple[str, ast.ClassDef]]:
        chain = [(path, cls)]
        for base in cls.bases:
            # A generic base, as in ReadTaskCase[T], names its class before the [.
            if isinstance(base, ast.Subscript):
                base = base.value
            if isinstance(base, ast.Name):
                hit = self._find(path, base.id)
                if hit is not None:
                    chain += self._ancestry(*hit)
        return chain

    def _class(self, case: str, name: str) -> tuple[str, ast.ClassDef]:
        path = f"tests/{case}.py"
        classes = [n for n in self.trees[path].body if isinstance(n, ast.ClassDef)]
        # A parameter matrix appends its values, as in "WaitSamplesAll_65537".
        hits = [c for c in classes if name == c.name or name.startswith(f"{c.name}_")]
        if hits:
            return path, max(hits, key=lambda c: len(c.name))
        # A module holding one test class names its case after the module or the
        # sequence entry, not the class.
        tests = [
            c
            for c in classes
            if not c.name.startswith("_")
            and "TestCase" in {a.name for _, a in self._ancestry(path, c)}
        ]
        if len(tests) != 1:
            raise ValueError(f"no class for {case} › {name}")
        return path, tests[0]

    def resolve(self, case: str, *, name: str) -> Case:
        path, cls = self._class(case, name)
        chain = self._ancestry(path, cls)
        names = {c.name for _, c in chain}
        skipped: dict[str, str] = {}
        for _, c in chain:
            for node in ast.walk(c):
                if isinstance(node, ast.If):
                    for os_name, system in PLATFORMS.items():
                        reason = platform_skip(node, system=system)
                        if reason is not None:
                            skipped.setdefault(os_name, reason)
        tags = [
            "playwright" if "ConsoleCase" in names else "headless",
            # Simulated devices connect through the Driver, a remote Driver case starts
            # one on another machine, and a configured task runs on one.
            "driver"
            if {"SimulatorCase", "RemoteDriverCase"} & names
            or any(p in self.configures for p, _ in chain)
            else "no-driver",
        ]
        runs = set(PLATFORMS) - set(skipped)
        if runs == {"windows"}:
            tags.append("windows-only")
        elif "windows" not in runs:
            tags.append("not-windows")
        return Case(
            source=f"integration/{path}#L{cls.lineno}", tags=tags, skipped=skipped
        )


def platform_skip(node: ast.If, *, system: str) -> str | None:
    """Returns the skip reason when node gates a skip on the platform and the gate
    holds for system, as in
    `if platform.system().lower() != "windows": self.skip(...)`, or the same with
    the older `auto_pass`."""
    test = node.test
    if not (
        isinstance(test, ast.Compare)
        and len(test.ops) == 1
        and isinstance(test.ops[0], (ast.Eq, ast.NotEq))
        and isinstance(test.comparators[0], ast.Constant)
        and "system" in ast.unparse(test.left)
    ):
        return None
    if (system == test.comparators[0].value) != isinstance(test.ops[0], ast.Eq):
        return None
    for stmt in node.body:
        for call in ast.walk(stmt):
            if (
                isinstance(call, ast.Call)
                and isinstance(call.func, ast.Attribute)
                # Sources before skip() gate the case with auto_pass().
                and call.func.attr in ("skip", "auto_pass")
            ):
                msg = call.keywords[0].value if call.keywords else call.args[0]
                if isinstance(msg, ast.Constant) and isinstance(msg.value, str):
                    return msg.value
                return "Skipped"
    return None


def spaces_key(version: str) -> str:
    """Returns the key of a release's data, as in docs/reliability/0.61/run.json."""
    m = re.fullmatch(r"(\d+\.\d+)\.\d+", version)
    if m is None:
        sys.exit(f"--version must be a release such as 0.61.0, not {version}")
    return SPACES_KEY.format(train=m.group(1))


def upload(body: str, *, key_name: str) -> None:
    key = os.environ.get("DO_SPACES_KEY")
    secret = os.environ.get("DO_SPACES_SECRET")
    if key is None or secret is None:
        sys.exit("DO_SPACES_KEY and DO_SPACES_SECRET must be set")
    # Imported here so the tests, which never upload, run without boto3.
    import boto3

    boto3.client(
        "s3",
        endpoint_url=SPACES_ENDPOINT,
        region_name="us-east-1",
        aws_access_key_id=key,
        aws_secret_access_key=secret,
    ).put_object(
        Bucket=SPACES_BUCKET,
        Key=key_name,
        Body=body.encode(),
        ACL="public-read",
        ContentType="application/json",
        # The docs build must read the newest upload, never a cached copy.
        CacheControl="no-cache",
    )


def run_id_of(url: str) -> str:
    m = re.search(r"/runs/(\d+)", url)
    if m is None:
        sys.exit(f"not a workflow run URL: {url}")
    return m.group(1)


def run_jobs(rid: str) -> list[dict[str, Any]]:
    # GitHub returns HTTP 502 for pages of 50 or more jobs on a full release run.
    return [
        json.loads(line)
        for line in gh(
            "api",
            "--paginate",
            f"repos/{REPO}/actions/runs/{rid}/jobs?per_page=30",
            "-q",
            ".jobs[]|{name,conclusion,html_url,labels,started_at,completed_at}|tojson",
        ).splitlines()
    ]


def case_rows(
    summary: dict[str, Any], *, suite: int, runner_os: str, cases: Cases
) -> list[list[Any]]:
    """Returns a test row for each case in a test conductor summary."""
    rows = []
    for t in summary["tests"]:
        case = cases.resolve(t["case"], name=t["name"])
        state = TC_STATES[t["status"]]
        message = t.get("skip_reason" if state == "skipped" else "error_message")
        # Runs before SKIPPED existed report an auto-passed case as PASSED.
        if state == "passed" and runner_os in case.skipped:
            state, message = "skipped", case.skipped[runner_os]
        rows.append(
            [
                suite,
                f"{t['case']} › {t['name']}",
                state,
                message,
                t.get("duration_s"),
                case.source,
                case.tags,
            ]
        )
    return rows


def shipped_changes(root: Path, *, base: str, head: str) -> list[str]:
    """Lists the files that differ between two commits, except in folders that hold no
    shipped code: the Toolchain folders, the websites and docs, and CI config."""
    toolchain = [d for p, _, dirs in JOBS.values() if p == "toolchain" for d in dirs]
    return subprocess.run(
        [
            "git",
            "diff",
            "--name-only",
            base,
            head,
            "--",
            ".",
            *[f":(exclude){d}" for d in toolchain + UNSHIPPED],
        ],
        cwd=root,
        check=True,
        capture_output=True,
        text=True,
    ).stdout.split()


def hardware_suites(
    summaries: list[dict[str, Any]], *, job: dict[str, Any], cases: Cases, first: int
) -> tuple[list[dict[str, Any]], list[list[Any]]]:
    """Returns a suite for each test conductor run of a hardware run, and their test
    rows, which index the suites from first. Of runs with the same name, as in
    run-<time>-tc_hitl, the last one in summaries wins. Exits if a run of HITL_RUNS has
    no summary, as when a timeout or a cancel stopped it."""
    latest = {summary["run"]["name"]: summary for summary in summaries}
    missing = HITL_RUNS - set(latest)
    if missing:
        sys.exit(f"hardware run has no summary for {sorted(missing)}")
    suites = []
    rows = []
    for name, summary in latest.items():
        suites.append(
            {
                "job": name.removeprefix("tc_").replace("_", "-"),
                "product": "driver",
                "lang": "py",
                "kind": "system",
                "tags": ["e2e", "hardware"],
                "os": HITL_OS,
                "conclusion": job["conclusion"],
                "url": job["html_url"],
                "count": len(summary["tests"]),
            }
        )
        rows += case_rows(
            summary, suite=first + len(suites) - 1, runner_os=HITL_OS, cases=cases
        )
    return suites, rows


def hardware(
    url: str, *, sha: str, cases: Cases, first: int
) -> tuple[dict[str, Any], list[dict[str, Any]], list[list[Any]]]:
    """Reads a Test - HITL run. Returns the run, a suite for each test conductor run in
    it, and their test rows, which index the suites from first. Exits if the run's
    commit differs from sha outside the folders that hold no shipped code."""
    rid = run_id_of(url)
    run = json.loads(gh("api", f"repos/{REPO}/actions/runs/{rid}"))
    head = run["head_sha"]
    subprocess.run(["git", "fetch", "-q", "origin", head], cwd=ROOT, check=True)
    changed = shipped_changes(ROOT, base=sha, head=head)
    if changed:
        sys.exit(f"run {rid} tested other code than {sha}: {changed}")
    (job,) = [j for j in run_jobs(rid) if j["name"] == HITL_JOB]
    with tempfile.TemporaryDirectory() as tmp:
        gh("run", "download", rid, "-R", REPO, "-n", HITL_ARTIFACT, "-D", tmp)
        summaries = [
            json.loads(path.read_text())
            for path in sorted(Path(tmp).glob("run-*/summary.json"))
        ]
    suites, rows = hardware_suites(summaries, job=job, cases=cases, first=first)
    info = {
        "id": int(rid),
        "url": run["html_url"],
        "sha": head,
        "started_at": job["started_at"],
        "ended_at": job["completed_at"],
    }
    return info, suites, rows


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("run_url")
    parser.add_argument("--version", required=True, help="release the run tested")
    parser.add_argument("--out", type=Path, help="write here instead of uploading")
    parser.add_argument(
        "--hitl",
        metavar="RUN_URL",
        help="Test - HITL run of the same code, whose tests ran on real hardware",
    )
    parser.add_argument(
        "--manual-pass",
        action="append",
        default=[],
        metavar="REASON",
        help="skip reason whose tests someone ran by hand, and all passed",
    )
    parser.add_argument(
        "--manual-note",
        help="why the --manual-pass tests were run by hand, shown on the page",
    )
    args = parser.parse_args()
    key_name = spaces_key(args.version)
    rid = run_id_of(args.run_url)

    run = json.loads(gh("api", f"repos/{REPO}/actions/runs/{rid}"))
    sha = run["head_sha"]
    subprocess.run(["git", "fetch", "-q", "origin", sha], cwd=ROOT, check=True)
    jobs = ci_jobs(run["path"], jobs=run_jobs(rid))
    if not jobs:
        sys.exit(f"{run['path']} does not run CI")

    suites: list[dict[str, Any]] = []
    tests: list[list[Any]] = []

    for (key, runner_os), job in suite_jobs(jobs).items():
        product, lang, dirs = JOBS[key]
        conclusion = job["conclusion"]
        if conclusion == "skipped":
            continue
        state = {"success": "passed", "failure": "failed"}.get(conclusion, "unknown")
        found = enumerate_tests(ROOT, sha=sha, lang=lang, dirs=dirs)
        suites.append(
            {
                "job": key,
                "product": product,
                "lang": lang,
                "kind": "unit",
                "tags": ["unit", FRAMEWORKS[lang]],
                "os": runner_os,
                "conclusion": conclusion,
                "url": job["html_url"],
                "count": len(found),
            }
        )
        s = len(suites) - 1
        for path, line, name in found:
            # A failed job's log does not say which of its tests failed.
            tests.append(
                [
                    s,
                    f"{path} › {name}",
                    "unknown" if state == "failed" else state,
                    None,
                    None,
                    f"{path}#L{line}",
                ]
            )

    tc_jobs = {}
    for job in jobs:
        m = TC_JOB_NAME.match(job["name"])
        if m:
            tc_jobs[(m.group(1), m.group(2))] = job

    cases = Cases(integration_sources(ROOT, sha=sha))
    with tempfile.TemporaryDirectory() as tmp:
        subprocess.run(
            [
                "gh",
                "run",
                "download",
                rid,
                "-R",
                REPO,
                "-p",
                "test-results-*",
                "-D",
                tmp,
            ],
            check=True,
        )
        for art in sorted(Path(tmp).iterdir()):
            m = TC_ARTIFACT.match(art.name)
            if m is None:
                raise ValueError(f"unknown test results artifact: {art.name}")
            runner_os = os_of(m["runner"])
            summaries = sorted(art.glob("run-*/summary.json"))
            if not summaries:
                continue
            summary = json.loads(summaries[-1].read_text())
            job = tc_jobs[(runner_os, m["job"])]
            suites.append(
                {
                    # Shards share their target's key, so a test's runs on each OS
                    # group into one test.
                    "job": f"integration-{m['target']}",
                    "product": TARGETS[m["target"]],
                    "lang": "py",
                    "kind": "system",
                    "tags": ["e2e"],
                    "os": runner_os,
                    "conclusion": job["conclusion"],
                    "url": job["html_url"],
                    "count": len(summary["tests"]),
                }
            )
            tests += case_rows(
                summary, suite=len(suites) - 1, runner_os=runner_os, cases=cases
            )

    hitl = None
    if args.hitl is not None:
        hitl, hitl_suites, hitl_tests = hardware(
            args.hitl, sha=sha, cases=cases, first=len(suites)
        )
        suites += hitl_suites
        tests += hitl_tests

    if bool(args.manual_pass) != (args.manual_note is not None):
        sys.exit("--manual-pass and --manual-note go together")
    reasons = {t[3] for t in tests if t[2] == "skipped"}
    for reason in args.manual_pass:
        if reason not in reasons:
            sys.exit(f"no skipped tests with reason {reason!r}: {sorted(reasons)}")

    data = {
        "version": 1,
        "run": {
            "id": int(rid),
            "url": run["html_url"],
            "sha": sha,
            "version": args.version,
            "branch": run["head_branch"],
            "event": run["event"],
            # A Release run goes on to build and publish after CI.
            "started_at": min(j["started_at"] for j in jobs),
            "ended_at": max(j["completed_at"] for j in jobs),
            "conclusion": run["conclusion"],
            "manual_passes": args.manual_pass,
            "manual_note": args.manual_note,
            "jobs": len(jobs),
        },
        "hardware": hitl,
        "products": [{"key": k, "name": n} for k, n in PRODUCTS],
        "suites": suites,
        "tests": tests,
    }
    body = json.dumps(data, separators=(",", ":"))
    if args.out is not None:
        args.out.write_text(body)
        dest = str(args.out)
    else:
        upload(body, key_name=key_name)
        dest = f"s3://{SPACES_BUCKET}/{key_name}"
    counts: dict[str, int] = {}
    for t in tests:
        counts[t[2]] = counts.get(t[2], 0) + 1
    print(f"{len(tests)} tests from {len(suites)} suites -> {dest}: {counts}")


if __name__ == "__main__":
    main()
