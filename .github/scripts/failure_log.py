#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reads the log of a failed CI job and tells why the job failed.

    python3 failure_log.py <log> [<annotations>]

`read` takes the job's log and the messages of its annotations, since GitHub writes a
lost runner only to the annotations. It returns one of these kinds:

- infra: the runner, the disk, the memory, the network, a package mirror, a registry, a
  rate limit, or a timeout stopped the job. A lost runner, a lack of memory, and the
  runner's own full-disk messages win over failed tests, since they make tests fail.
  The others count only when no test failed. A tool's `no space left on device` is one
  of the others, since specs that inject ENOSPC print it too.
- collateral: the job stopped because its merge group left the queue.
- tests: tests failed. It names each test and, where the log tells, its file from the
  root of the repository. Ginkgo, `go test`, Vitest, pytest, GoogleTest, Bazel, and the
  integration conductor are known.
- unknown: none of the above, such as a build or lint error.

Each kind but collateral also names the integration conductor cases that failed and
then passed on their retry.

`flaky` matches tests against the list of files in `.github/flakes.json`, which holds
the test files that two or more flake fixes changed. Each entry has:

- path: the test file from the repository root.
- fixes: the numbers of the flake-fix pull requests that changed it.
- last_fixed: the ISO date (YYYY-MM-DD) that the newest of them merged.

An entry for a file that a later change renamed only stops matching, so no check fails
on it.
"""

import json
import re
import sys
from collections import Counter
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Literal

Kind = Literal["infra", "collateral", "tests", "unknown"]

_TIMESTAMP = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z ?")
_ANSI = re.compile(r"\x1b\[[0-9;]*[A-Za-z]")
# Causes that make tests fail, so they win over failed tests.
_HARD = (
    (
        "runner lost",
        r"lost communication with the server|runner has received a shutdown signal",
    ),
    # The runner prints these. A test that injects ENOSPC prints only the soft text.
    (
        "disk full",
        r"System\.IO\.IOException: No space left on device"
        r"|not enough space on the disk|You are running out of disk space",
    ),
    (
        "out of memory",
        r"JavaScript heap out of memory|fatal error: (runtime: )?out of memory"
        r"|Out of memory: Killed process|\boom-kill|signal: killed|exit code 137\b",
    ),
)
# Causes that a failed test can also print, so they count only when no test failed.
_SOFT = (
    (
        "registry",
        r"\btoomanyrequests\b|(ghcr\.io|docker\.io)\S*.*\b(denied|unauthorized"
        r"|50[234]|i/o timeout|TLS handshake timeout|connection reset by peer"
        r"|failed to authorize)",
    ),
    (
        "rate limit",
        r"API rate limit exceeded|secondary rate limit|429 Too Many Requests",
    ),
    (
        "network",
        r"Could not resolve host|Temporary failure in name resolution"
        r"|getaddrinfo (ENOTFOUND|EAI_AGAIN)|TLS handshake timeout",
    ),
    ("disk full", r"(?i:no space left on device)|\bENOSPC\b"),
    ("package mirror", r"^E: (Failed to fetch|Unable to fetch some archives)"),
    (
        "timeout",
        r"exceeded the maximum execution time|The action has timed out"
        r"|##\[error\]The operation was canceled",
    ),
)
_COLLATERAL = re.compile(r"^merge group \S+ left the queue")
# The repository root in a runner path, such as D:/a/synnax/synnax/, or /synnax/ in a
# container.
_ROOT = re.compile(r"^(?:.*?/synnax)?/synnax/")
_GINKGO = re.compile(r"^\s*\[(FAIL|TIMEDOUT|PANICKED|INTERRUPTED)\] (.+)$")
_LOCATION = re.compile(r"^\s*(\S+\.go):\d+")
_GO_TEST = re.compile(r"^\s*--- FAIL: (\S+)")
_VITEST = re.compile(
    r"^\s*FAIL\s+(?:\S+(?:\s+\(\S+\))?\s+)?(\S+\.(?:spec|test)\.[cm]?[jt]sx?)"
    r"(?:\s+>\s+(.+?)|\s+\[.*\])?\s*$"
)
_PACKAGE = re.compile(r"command \((\S+)\)")
# A parametrized id in brackets can hold spaces and ` - `.
_PYTEST = re.compile(
    r"^(?:FAILED|ERROR) (\S+?\.py)(?:::(\S+?(?:\[.*?\])?))?(?: - .*)?$"
)
_ROOTDIR = re.compile(r"^rootdir: (.+)$")
_GTEST = re.compile(r"^\[\s+FAILED\s+\] ([\w/]+\.[\w/]+)(?:,| \(| *$)")
_BAZEL = re.compile(r"^(//[^\s:]+):(\S+)\s+(FAILED|TIMEOUT) in")
_CONDUCTOR = re.compile(r"^(?:❌|⏰|💀) (\S+)")
# A case that failed and then passed when the conductor ran it again.
_RETRIED = re.compile(r"^\u26a0\ufe0f? (\S+)")
_RULE = "=" * 60
_SUMMARY = "TEST EXECUTION SUMMARY"
_TAIL_LINES = 60
# The line that ends the step that failed.
_STEP_FAILED = "##[error]Process completed with exit code"
# The end of a test's own name in its full name, such as `suite > test`.
_NAME_END = re.compile(r"/|::| > ")
_ERROR_WORD = re.compile(
    r"(?i)\b(exception|error|fail(ed|ure)?|panic|assert\w*|timed? ?out)\b"
)
# The lines kept before and after the first error of a test.
_BEFORE = 10
_AFTER = 50
_GH_ERROR = "##[error]"
_GROUP_RUN = "##[group]Run "
_CHECKOUT = "##[group]Run actions/checkout@"
# A line that tells what went wrong, such as `TimeoutError: …` or `panic: …`.
_CAUSE = re.compile(
    r"\b\w*(?:Error|Exception)\b:|\bAssertionError\b|\b(?:ERROR|EXCEPTION):"
    r"|^\s*(?:panic:|\[FAILED\]|Expected\b)"
)
# Ginkgo writes the rest of a failure message on the lines after `[FAILED]`.
_GINKGO_CAUSE = re.compile(r"^\s*\[FAILED\]")
_GINKGO_LINES = 3
# The line where a conductor test ends with a failure.
_ENDED = re.compile(r" > (?:FAILED|TIMEOUT|KILLED)\b")
# A line of the conductor's summary, one for each test.
_STATUS = re.compile(r"^(?:✅|❌|⏰|💀) ")
# The start of a conductor line: its time and the name of its test.
_PREFIX = re.compile(r"^\d\d:\d\d:\d\d\.\d+ \| \S+ > ")


@dataclass(frozen=True, kw_only=True)
class FailedTest:
    """A failed test. file is the path of its test file from the repository root, or
    from the root of its package when the log does not name the package. It is empty
    when the log does not name a file."""

    file: str
    name: str

    def key(self) -> str:
        """Returns the name that stays the same for the test across runs, OSes, and
        browsers."""
        return f"{self.file}: {self.name}" if self.file else self.name


@dataclass(frozen=True, kw_only=True)
class Verdict:
    kind: Kind
    reason: str
    tests: tuple[FailedTest, ...]
    # The last lines of the step that failed.
    tail: str
    # The lines around the first error of each test, by its key, where the log names
    # the test next to the error.
    errors: dict[str, str] = field(default_factory=dict)
    # The first line that tells an error in each test's own block of the log, by its
    # key. A test can have a cause and no entry in errors.
    causes: dict[str, str] = field(default_factory=dict)
    # The first error that GitHub logged other than the exit code of a step, or else
    # the last output line of the step that failed.
    error: str = ""
    # The integration conductor cases that failed and then passed on their retry.
    retried: tuple[FailedTest, ...] = ()


def clean(log: str) -> list[str]:
    """Returns the lines of log without timestamps and color codes."""
    return [_ANSI.sub("", _TIMESTAMP.sub("", line)) for line in log.splitlines()]


def _repo_path(path: str) -> str:
    return _ROOT.sub("", path.replace("\\", "/"))


def _join(root: str, path: str) -> str:
    return f"{root.rstrip('/')}/{path}" if root else path


def _ginkgo(lines: list[str]) -> list[FailedTest]:
    found = []
    for i, line in enumerate(lines):
        match = _GINKGO.match(line)
        if not match:
            continue
        location = _LOCATION.match(lines[i + 1]) if i + 1 < len(lines) else None
        if not location:
            continue
        name = " ".join(match.group(2).replace("[It] ", "").split())
        found.append(FailedTest(file=_repo_path(location.group(1)), name=name))
    return found


def _go_test(lines: list[str]) -> list[FailedTest]:
    return [
        FailedTest(file="", name=m.group(1)) for m in map(_GO_TEST.match, lines) if m
    ]


def _vitest(lines: list[str]) -> list[FailedTest]:
    found = []
    for i, line in enumerate(lines):
        match = _VITEST.match(line)
        if not match:
            continue
        # The package folder shows only in the error that ends the run.
        root = next(
            (_repo_path(m.group(1)) for m in map(_PACKAGE.search, lines[i + 1 :]) if m),
            "",
        )
        name = match.group(2) or "(file)"
        found.append(FailedTest(file=_join(root, match.group(1)), name=name))
    return found


def _pytest(lines: list[str]) -> list[FailedTest]:
    root = ""
    found = []
    for line in lines:
        # A job can run pytest in several packages, and each run prints its own root.
        if match := _ROOTDIR.match(line):
            root = _repo_path(match.group(1))
        elif match := _PYTEST.match(line):
            file = _join(root, match.group(1).replace("\\", "/"))
            found.append(FailedTest(file=file, name=match.group(2) or "(file)"))
    return found


def _bazel(lines: list[str]) -> list[FailedTest]:
    failed: list[str] = []
    timed_out: list[str] = []
    for m in map(_BAZEL.match, lines):
        if m:
            path = f"{m.group(1)[2:]}/{m.group(2)}"
            (failed if m.group(3) == "FAILED" else timed_out).append(path)
    names = [m.group(1) for m in map(_GTEST.match, lines) if m]
    # A test name maps to a target only when one target failed. With more, the log
    # does not tell which target printed no name, such as one that crashed, so each
    # target is named too. A timed-out target prints no test name.
    file = failed[0] if len(failed) == 1 else ""
    found = [FailedTest(file=file, name=n) for n in names]
    targets = timed_out if names and len(failed) == 1 else failed + timed_out
    return found + [FailedTest(file=t, name=t.rsplit("/", 1)[1]) for t in targets]


def _cases(lines: list[str]) -> list[str]:
    """Returns the lines of each conductor case. The conductor prints one line per case
    between a rule and the rule above its summary, each with the lines of its error
    after it. Other scripts print ❌ lines too, so only that block counts."""
    found = []
    for end, line in enumerate(lines):
        if line != _SUMMARY or end == 0 or lines[end - 1] != _RULE:
            continue
        start = next((i for i in range(end - 2, -1, -1) if lines[i] == _RULE), end - 1)
        found += lines[start + 1 : end - 1]
    return found


def _conductor(lines: list[str]) -> list[FailedTest]:
    return [
        FailedTest(file="", name=f"integration {m.group(1)}")
        for m in map(_CONDUCTOR.match, _cases(lines))
        if m
    ]


def _conductor_causes(lines: list[str]) -> dict[str, str]:
    """Returns the first line of the error that the conductor's summary gives each
    failed case, by its key."""
    causes: dict[str, str] = {}
    key = None
    for line in _cases(lines):
        if match := _CONDUCTOR.match(line):
            key = f"integration {match.group(1)}"
        elif _RETRIED.match(line) or line.startswith("✅"):
            key = None
        elif key and key not in causes:
            text = _PREFIX.sub("", line).strip()
            if text.startswith("ERROR: "):
                causes[key] = text
    return causes


def _retried(lines: list[str]) -> tuple[FailedTest, ...]:
    """Returns the conductor cases that failed and then passed on their retry."""
    found = [
        FailedTest(file="", name=f"integration {m.group(1)}")
        for m in map(_RETRIED.match, _cases(lines))
        if m
    ]
    return tuple(dict.fromkeys(found))


def failed_tests(lines: list[str]) -> list[FailedTest]:
    """Returns the failed tests that lines name, each one time, in order."""
    ginkgo = _ginkgo(lines)
    # A Ginkgo suite also fails its `go test` function.
    found = ginkgo or _go_test(lines)
    found += _vitest(lines) + _pytest(lines) + _bazel(lines) + _conductor(lines)
    return list(dict.fromkeys(found))


def _step(lines: list[str]) -> list[str]:
    """Returns the lines up to the end of the last step that failed. The steps that
    run after it, such as an upload of the results, are left out. A job can run its
    tests after an earlier step fails, so the last failed step is the one kept."""
    end = next(
        (i for i, line in enumerate(lines) if line.startswith("Post job cleanup")),
        len(lines),
    )
    end = next(
        (i for i in range(end - 1, -1, -1) if lines[i].startswith(_STEP_FAILED)),
        end,
    )
    return [line for line in lines[:end] if not line.startswith("##[")]


def _tail(lines: list[str]) -> str:
    return "\n".join(_step(lines)[-_TAIL_LINES:]).strip()


def _errors(
    lines: list[str], tests: tuple[FailedTest, ...]
) -> tuple[dict[str, str], dict[str, str]]:
    """Returns the lines around the first line that names each test and an error, and
    the first line that tells an error in the test's own block of the log. The two
    searches are apart, so a test can have a cause and no lines. A test whose short
    name is the same as that of another failed test gets neither, since the log does
    not tell which of them printed the error."""
    step = _step(lines)
    needles = {
        test: _NAME_END.split(test.name.removeprefix("integration "))[-1]
        for test in tests
    }
    counts = Counter(needles.values())
    found = {}
    causes = {}
    for test, needle in needles.items():
        if len(needle) < 4 or counts[needle] > 1:
            continue
        name = re.compile(rf"(?<!\w){re.escape(needle)}(?!\w)")
        # The error word must be outside the name, which can hold one itself.
        at = next(
            (
                i
                for i, line in enumerate(step)
                if name.search(line) and _ERROR_WORD.search(name.sub(" ", line))
            ),
            None,
        )
        if at is not None:
            lines_around = step[max(0, at - _BEFORE) : at + _AFTER]
            found[test.key()] = "\n".join(lines_around).strip()
    names = {
        test: re.compile(rf"(?<!\w){re.escape(needle)}(?!\w)")
        for test, needle in needles.items()
        if len(needle) >= 4 and counts[needle] == 1
    }
    for test, name in names.items():
        others = [n for t, n in names.items() if t != test]
        cause = _test_cause(step, name, others)
        if cause:
            causes[test.key()] = cause
    return found, causes


def _names(line: str, name: re.Pattern[str]) -> bool:
    # Ginkgo puts `[It]` inside the full name of a spec.
    return name.search(line.replace("[It] ", "")) is not None


def _test_cause(
    step: list[str], name: re.Pattern[str], others: list[re.Pattern[str]]
) -> str:
    """Returns the first line that tells an error in a block of the test that name
    matches, or no text. A block starts at a line that names the test. It ends before a
    line that names another failed test, after the line where the conductor failed the
    test, or after _AFTER lines. The conductor's summary lines under the test count as
    a block too."""
    blocks: list[list[str]] = []
    for start, line in enumerate(step):
        if not _names(line, name):
            continue
        block: list[str] = []
        if _STATUS.match(line):
            for after in step[start + 1 : start + 1 + _AFTER]:
                if _STATUS.match(after) or after == _RULE:
                    break
                block.append(after)
            blocks.append(block)
            continue
        for after in step[start : start + _AFTER]:
            if block and any(_names(after, other) for other in others):
                break
            block.append(after)
            if _ENDED.search(after) and _names(after, name):
                break
        blocks.append(block)
    for block in blocks:
        at = next((i for i, line in enumerate(block) if _CAUSE.search(line)), None)
        if at is None:
            continue
        cause = [block[at]]
        if _GINKGO_CAUSE.match(block[at]):
            for line in block[at + 1 : at + 1 + _GINKGO_LINES]:
                if not line.strip():
                    break
                cause.append(line)
        return " ".join(_PREFIX.sub("", " ".join(cause)).split())
    return ""


def _error(lines: list[str]) -> str:
    """Returns the first error that GitHub logged other than the exit code of a step,
    or else the last output line of the step that failed, or no text."""
    errors = [
        line.removeprefix(_GH_ERROR).strip()
        for line in lines
        if line.startswith(_GH_ERROR) and not line.startswith(_STEP_FAILED)
    ]
    if errors:
        return errors[0]
    end = next(
        (i for i in range(len(lines) - 1, -1, -1) if lines[i].startswith(_STEP_FAILED)),
        None,
    )
    if end is None:
        return ""
    # GitHub prints the command, shell, and env of a step in a group before its output.
    start = next(
        (i for i in range(end - 1, -1, -1) if lines[i].startswith(_GROUP_RUN)), -1
    )
    in_group = start >= 0
    out = []
    for line in lines[start + 1 : end]:
        if line.startswith("##[group]"):
            in_group = True
        elif line.startswith("##[endgroup]"):
            in_group = False
        elif not in_group and line.strip() and not line.startswith("##["):
            out.append(line.strip())
    return out[-1] if out else ""


def _drop_retried(lines: list[str], notes: list[str]) -> tuple[list[str], list[str]]:
    """Returns lines and notes, the job's annotations, without each checkout that failed
    right before another checkout. A workflow tries a failed checkout again, so its
    error did not fail the job."""
    starts = [i for i, line in enumerate(lines) if line.startswith(_GROUP_RUN)]
    out = lines[: starts[0]] if starts else list(lines)
    dropped: list[str] = []
    for n, start in enumerate(starts):
        end = starts[n + 1] if n + 1 < len(starts) else len(lines)
        step = lines[start:end]
        errors = [
            line.removeprefix(_GH_ERROR).strip()
            for line in step
            if line.startswith(_GH_ERROR)
        ]
        if (
            step[0].startswith(_CHECKOUT)
            and errors
            and end < len(lines)
            and lines[end].startswith(_CHECKOUT)
        ):
            dropped += errors
        else:
            out += step
    # Each error also leaves an annotation.
    kept = []
    for note in notes:
        if note.strip() in dropped:
            dropped.remove(note.strip())
        else:
            kept.append(note)
    return out, kept


def _cause(causes: tuple[tuple[str, str], ...], text: str) -> str | None:
    return next((name for name, p in causes if re.search(p, text, re.MULTILINE)), None)


def read(log: str, annotations: str = "") -> Verdict:
    """Returns why the job with log and the messages of its annotations failed."""
    lines, notes = _drop_retried(clean(log), clean(annotations))
    text = "\n".join([*notes, *lines])
    tail = _tail(lines) or annotations.strip()
    error = _error(lines)
    again = _retried(lines)
    if any(_COLLATERAL.match(line) for line in lines):
        return Verdict(
            kind="collateral", reason="group left the queue", tests=(), tail=tail
        )
    hard = _cause(_HARD, text)
    if hard:
        return Verdict(
            kind="infra", reason=hard, tests=(), tail=tail, error=error, retried=again
        )
    tests = tuple(failed_tests(lines))
    if tests:
        errors, causes = _errors(lines, tests)
        return Verdict(
            kind="tests",
            reason="tests failed",
            tests=tests,
            tail=tail,
            errors=errors,
            causes={**causes, **_conductor_causes(lines)},
            error=error,
            retried=again,
        )
    soft = _cause(_SOFT, text)
    if soft:
        return Verdict(
            kind="infra", reason=soft, tests=(), tail=tail, error=error, retried=again
        )
    return Verdict(
        kind="unknown",
        reason="no test failed",
        tests=(),
        tail=tail,
        error=error,
        retried=again,
    )


def _stem(path: str) -> str:
    # A Bazel target names its test file without the extension.
    return re.sub(r"\.(cpp|cc|go|py|[cm]?[jt]sx?)$", "", path)


def _same_file(a: str, b: str) -> bool:
    a, b = _stem(a), _stem(b)
    return a == b or a.endswith(f"/{b}") or b.endswith(f"/{a}")


def flaky(test: FailedTest, flakes: list[dict[str, Any]]) -> dict[str, Any] | None:
    """Returns the entry of flakes, the list in `.github/flakes.json`, for the file of
    test, or None."""
    if not test.file:
        return None
    return next((f for f in flakes if _same_file(test.file, f["path"])), None)


def main(argv: list[str]) -> None:
    annotations = Path(argv[2]).read_text() if len(argv) > 2 else ""
    verdict = read(Path(argv[1]).read_text(errors="replace"), annotations)
    print(
        json.dumps(
            {
                "kind": verdict.kind,
                "reason": verdict.reason,
                "tests": [t.key() for t in verdict.tests],
            },
            indent=2,
        )
    )


if __name__ == "__main__":
    main(sys.argv)
