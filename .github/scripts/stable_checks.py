#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The CI checks that fail the same way on a rerun: builds, exports, types, spelling,
lint, format, and generated files.

rerun_merge_group.py does not rerun such a failure, and pull_unmergeable.py removes its
pull request with no wait."""

import re
from typing import Any, NamedTuple

Run = dict[str, Any]
Job = dict[str, Any]

# The jq filter that prints each job of a run as failed and passed read it.
JOBS = """.jobs[] | {id, name, conclusion, runner_id, completed_at,
  steps: [.steps[]? | {name, conclusion}]} | tojson"""
# The steps that run a check, by the workflow that holds them. A step that also tests is
# not here, since a rerun can fix it. An earlier step installs the tools of a check, but
# a build can still download Go modules, crates, or Bazel repositories.
STEPS = {
    "bench.cpp.yaml": ("Build",),
    "build.core.cross.yaml": ("Build Core",),
    "build.docker.yaml": ("Build the binary",),
    "build.manager.yaml": ("Build workspace packages",),
    "build.site.yaml": ("Build",),
    "build.synnax.yaml": (
        "Build Console web assets",
        "Build Core",
        "Build Driver (Linux)",
        "Build Driver (NI Linux Real-Time)",
        "Build Driver (Windows)",
        "Build Driver (macOS)",
    ),
    "build.tauri.yaml": ("Build workspace packages", "Compile app"),
    "check.oracle.yaml": ("Build Oracle", "Run Oracle check"),
    "ci.yaml": (
        "Build the Vite plugin",
        "Build the check",
        "Check exports that only their own module's specs use",
        "Check for Python suppressions",
        "Check for new Go functions that nothing reaches",
        "Check for new dead Python code",
        "Check for new exported identifiers no other package uses",
        "Check formatting",
        "Check names that are public without need",
        "Check spelling",
        "Check the release notes",
        "Check unused code",
        "Lint",
        "Lint the styles of every package",
    ),
    "lint.actionlint.yaml": ("Run actionlint",),
    "lint.buildifier.yaml": ("Run Buildifier",),
    "test.copyright.yaml": ("Check copyright headers",),
    "test.cpp.yaml": ("Check client includes", "Check formatting", "Lint"),
    "test.docs.yaml": ("Build",),
    "test.format.yaml": ("Check formatting",),
    "test.go.yaml": (
        "Build the Ginkgo suites",
        "Check that go fix has no fixes",
        "Check that go.mod and go.sum are tidy",
        "Forbid //nolint directives",
        "Forbid Ginkgo specs without a suite",
        "Lint",
        "Type-check for Windows and macOS",
        "Verify `go generate` is up to date",
    ),
    "test.macos-installer.yaml": ("Build the Cores",),
    "test.py.yaml": (
        "Check dependencies",
        "Check docstrings",
        "Check formatting",
        "Check types",
        "Check types for Windows",
        "Lint",
    ),
    "test.tls.yaml": ("Build Core", "Build the TypeScript client"),
    "test.ts.yaml": ("Check circular dependencies", "Check types", "Lint"),
    "test.windows-installer.yaml": ("Build the Cores",),
}
# The shard in the name of a job, such as ", 2/6".
SHARD = re.compile(r"(, | \()\d+/\d+(?=\)$)")
_NAMES = frozenset(name for names in STEPS.values() for name in names)


class Check(NamedTuple):
    """A step of a CI job that runs a check in STEPS."""

    job: str
    step: str


def failed(jobs: list[Job]) -> list[Check]:
    """Returns the checks in STEPS that failed, at most one for each job. The first
    failed step of a job is its cause. A lost runner leaves no failed step, a timeout or
    a cancel gives another conclusion, and a setup step is not in STEPS, so a rerun
    handles each of these."""
    out = []
    for job in jobs:
        if job["conclusion"] != "failure":
            continue
        steps = [s["name"] for s in job["steps"] if s["conclusion"] == "failure"]
        if steps and steps[0] in _NAMES:
            out.append(Check(job["name"], steps[0]))
    return out


def passed(check: Check, run: Run, jobs: list[Job]) -> bool | None:
    """Returns True if check passed in the CI run that holds jobs, and None if the run
    skipped it. Returns False if it failed or has no result yet. It reads each shard of
    the job, since a new package moves the others between shards."""
    job = SHARD.sub("", check.job)
    ends: list[str | None] = []
    for j in jobs:
        # GitHub lists a skipped workflow call as one job with the name of the caller.
        if j["conclusion"] == "skipped" and f"{job} / ".startswith(f"{j['name']} / "):
            ends.append("skipped")
        elif SHARD.sub("", j["name"]) == job:
            ends.append(_end(j, check.step))
    if any(end not in ("success", "skipped") for end in ends):
        return False
    if "success" in ends:
        return True
    # A cancelled run skips the jobs that it did not start.
    if run["status"] == "completed":
        return None if run["conclusion"] == "success" else False
    return None if ends else False


def _end(job: Job, step: str) -> str | None:
    """Returns the conclusion of step in job, or None if it has none. After a failure or
    a cancel, a job skips the steps that are left, so they have none."""
    ends = [s["conclusion"] for s in job["steps"] if s["name"] == step]
    if ends and ends[0] != "skipped":
        return str(ends[0]) if ends[0] else None
    if job["conclusion"] in ("success", "skipped"):
        return "skipped"
    stopped = any(s["conclusion"] in ("failure", "cancelled") for s in job["steps"])
    return "skipped" if ends and job["conclusion"] is None and not stopped else None
