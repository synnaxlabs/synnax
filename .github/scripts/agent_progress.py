#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Tells a scheduled agent where the runs of its theme or area stopped.

Usage: agent_progress.py fetch <artifact> <dir>
       agent_progress.py start [--previous <progress.json>] [--units <file>]
       [--root <dir>] [--flat]
       agent_progress.py merge --previous <progress.json> --current <progress.json>
       --out <progress.json> [--run <id>] [--root <dir>]
       git diff --numstat --no-renames <base> HEAD | agent_progress.py packages
       agent_progress.py plan --areas <areas.json> --date <YYYY-MM-DD>
       [--previous <dir>] [--run <id>] [--out <plan.json>] [--max-lines <n>]
       [--root <dir>]
       agent_progress.py summary --dir <dir> --prs <prs.json> --jobs <jobs.json>
       --run-url <url> [--posted <dir>] [--record <file>] [--summary <file>]

A progress file is the JSON object `{"done": [...], "not_reached": [...]}`. Each entry
is a path from the repository root. An entry `<dir>/*` means the files directly in
`<dir>`. An agent writes the progress of its run to AGENT_PROGRESS.

`fetch` downloads the newest artifact of that name from a run on `main` into the
directory. A missing artifact leaves no file. A failed call leaves no file and exits 1.

`merge` writes the progress to save after a run to `--out`: `not_reached` of the run,
`done` of all runs, oldest first, and with `--run`, what the attempts of that run
finished. A run that wrote no file leaves the earlier
progress, and with neither file, `merge` writes nothing.

With `--units`, a file of one unit per line, `start` prints every unit: first the ones
the last run did not reach, then the ones no run finished, then the ones runs finished,
oldest first. This rotates the units between runs. A unit may carry text after a tab,
which progress entries leave out. With no units, `start` prints the entries the last run
did not reach. Both drop an entry that no longer exists. A missing or bad progress file
counts as a first run.

`packages` prints the directories of the changed source files, most added lines first.
It skips generated files.

`plan` splits the source files of each area, less test files and generated files,
into units of at most `--max-lines` lines. A file whose first lines hold `DO NOT EDIT`
is generated. A unit is a directory, `<dir>/*` for the files directly in a directory
over the limit, or one of those files when together they are over the limit too. A
directory that holds files of other areas is never a unit. Each unit gets a weekday
from a hash of its area and path (Sunday is 0), and the units of each area and weekday
pack into slices of at most `--max-lines` lines. It prints the slices of the weekday of
`--date` as a JSON matrix. With `--previous`, the directory of the last run's plan
(`bug-hunt-plan/plan.json`) and progress (`progress-bug-hunt-<id>/progress.json`), it
first adds the slices the last run left, then the units of each slice of the last run
that its attempts did not finish, and then the slices of the days after the last run's
date that no run planned. It prints at most `--limit` slices, saves the rest in the plan
for the next run, and fails when the limit is over the 256 jobs of a matrix.

`summary` prints the Slack text of a bug hunt run from the directory of its plan and
progress (laid out as for `plan --previous`), its PRs (`gh pr list --json
number,title,url,labels,state,createdAt`), and its jobs (the `jobs` of the GitHub API).
It names the slices that left units for the next run and, apart from them, the jobs
that failed and the step that failed in each. A job that a usage limit or a rejected
login stopped is named with that cause and how to run it again. `--posted` is a
directory of JSON lists of the review/human PRs that earlier posts of the run listed:
the text links the open ones on one line in place of one line each. `--record` writes
the review/human PRs the text lists on their own lines. With `--summary`, it adds every
PR, with its tier, to that file in Markdown.
"""

import argparse
import hashlib
import json
import re
import subprocess
import sys
from collections import Counter
from collections.abc import Iterable, Mapping
from dataclasses import asdict, dataclass, field
from datetime import date, timedelta
from fnmatch import fnmatch
from pathlib import Path, PurePosixPath
from typing import Any

SOURCE = {".go", ".ts", ".tsx", ".py", ".cpp", ".h", ".astro", ".rs"}
GENERATED = (
    "*.gen.*",
    "*_gen.*",
    "*/versions/*",
    "*.pb.go",
    "*_pb2*.py",
    "*_string.go",
    "*_generated.*",
)
TESTS = (
    "*_test.*",
    "*.spec.*",
    "*/test_*.py",
    "*/mock/*",
    "*/testutil/*",
    "*/mock.h",
    "*/mock_api.h",
    "*/testutil.h",
)
# A file with this text in its first lines is generated, as Go's convention marks it.
GENERATED_MARK = b"DO NOT EDIT"
_HEAD_LINES = 20
# The most `done` entries a progress file keeps.
MAX_DONE = 5_000
_TIMEOUT = 20


@dataclass(frozen=True, kw_only=True)
class Progress:
    done: list[str] = field(default_factory=list)
    not_reached: list[str] = field(default_factory=list)
    # The workflow run that saved the progress, and what its attempts finished.
    run: str = ""
    run_done: list[str] = field(default_factory=list)


def _entries(value: object) -> list[str]:
    if not isinstance(value, list):
        return []
    return [e.strip() for e in value if isinstance(e, str) and e.strip()]


def load(path: Path | None) -> Progress | None:
    """Returns the progress in the file, or None when the file is missing or is not a
    progress object."""
    if path is None or not path.is_file():
        return None
    try:
        raw = json.loads(path.read_text())
    except (json.JSONDecodeError, UnicodeDecodeError) as e:
        print(f"Ignoring the progress file {path}: {e}", file=sys.stderr)
        return None
    if not isinstance(raw, dict):
        return None
    run = raw.get("run")
    return Progress(
        done=_entries(raw.get("done")),
        not_reached=_entries(raw.get("not_reached")),
        run=run if isinstance(run, str) else "",
        run_done=_entries(raw.get("run_done")),
    )


def exists(root: Path, entry: str) -> bool:
    """Returns whether the entry names a path in the repository at root."""
    path = Path(entry.removesuffix("/*"))
    if path.is_absolute() or ".." in path.parts:
        return False
    target = root / path
    return target.is_dir() if entry.endswith("/*") else target.exists()


def _unique(entries: list[str]) -> list[str]:
    return list(dict.fromkeys(entries))


def latest_run(artifacts: list[dict[str, Any]]) -> int | None:
    """Returns the run of the first unexpired artifact from `main` in the list, which
    the API sorts newest first."""
    for a in artifacts:
        run = a.get("workflow_run") or {}
        if not a.get("expired") and run.get("head_branch") == "main":
            return int(run["id"])
    return None


def fetch(name: str, directory: Path, repo: str) -> bool:
    """Downloads the newest artifact of the name into the directory. Returns false when
    a call fails, and true when the download works or no artifact exists."""
    try:
        listed = subprocess.run(
            ["gh", "api", f"repos/{repo}/actions/artifacts?name={name}&per_page=20"],
            check=True,
            capture_output=True,
            text=True,
            timeout=_TIMEOUT,
        )
        run = latest_run(json.loads(listed.stdout)["artifacts"])
        if run is None:
            return True
        download = ["gh", "run", "download", str(run), "--repo", repo, "-n", name]
        subprocess.run(
            [*download, "--dir", str(directory)],
            check=True,
            capture_output=True,
            timeout=_TIMEOUT,
        )
    except (OSError, subprocess.SubprocessError, ValueError, KeyError, TypeError) as e:
        print(f"Could not fetch {name}: {e}", file=sys.stderr)
        return False
    return True


def merge(
    previous: Progress | None, current: Progress | None, root: Path, run: str = ""
) -> Progress | None:
    """Returns the progress to save after an attempt of the run, or None when there
    is none. `run_done` gathers what the attempts of the run finished."""
    if current is None:
        return previous
    earlier = previous.done if previous else []
    named = set(current.done) | set(current.not_reached)
    done = _unique([*(e for e in earlier if e not in named), *current.done])
    done = [e for e in done if exists(root, e)][-MAX_DONE:]
    same = previous.run_done if previous and run and previous.run == run else []
    return Progress(
        done=done,
        not_reached=current.not_reached,
        run=run,
        run_done=_unique([*same, *current.done]),
    )


def _key(unit: str) -> str:
    return unit.split("\t", 1)[0]


def _unit_of(entry: str, keys: set[str], root: Path, flat: bool) -> str | None:
    """Returns the unit that holds the entry: the entry itself, or for a file, the
    unit of its directory. A file in a unit's subdirectory counts for the unit unless
    the units are flat. A directory counts only for itself."""
    for form in (entry, entry.rstrip("/"), entry.removesuffix("/*")):
        if form in keys:
            return form
    path = PurePosixPath(entry.removesuffix("/*").rstrip("/"))
    if entry.endswith(("/", "/*")) or (root / path).is_dir():
        return None
    for unit in (f"{path.parent}/*", str(path.parent)):
        if unit in keys:
            return unit
    if not flat:
        for parent in path.parents:
            if str(parent) in keys:
                return str(parent)
    return None


def start(
    progress: Progress | None,
    root: Path,
    units: list[str] | None = None,
    *,
    flat: bool = False,
) -> list[str]:
    """Returns the entries the run starts with, in order. Flat units hold only the
    files directly in them."""
    progress = progress or Progress()
    if units is None:
        return _unique([e for e in progress.not_reached if exists(root, e)])
    by_key = {_key(u): u for u in units}
    keys = set(by_key)

    def of(entries: list[str]) -> list[str]:
        return _unique([u for e in entries if (u := _unit_of(e, keys, root, flat))])

    not_reached = of(progress.not_reached)
    done = [u for u in of(progress.done) if u not in set(not_reached)]
    named = set(not_reached) | set(done)
    new = [k for k in by_key if k not in named]
    return [by_key[k] for k in [*not_reached, *new, *done]]


def _source(path: str) -> bool:
    return PurePosixPath(path).suffix in SOURCE and not any(
        fnmatch(path, g) for g in GENERATED
    )


def packages(numstat: str) -> list[str]:
    """Returns the directories of the changed source files in `git diff --numstat`
    output, most added lines first. A file at the root has no directory, so it is
    left out."""
    added: Counter[str] = Counter()
    for line in numstat.splitlines():
        parts = line.split("\t")
        if len(parts) != 3 or not parts[0].isdigit() or not _source(parts[2]):
            continue
        parent = str(PurePosixPath(parts[2]).parent)
        if parent != ".":
            added[parent] += int(parts[0])
    return [d for d, n in sorted(added.items(), key=lambda i: (-i[1], i[0])) if n > 0]


def slices(
    lines: dict[str, int], max_lines: int, tracked: Iterable[str] = ()
) -> list[tuple[str, int]]:
    """Returns the units of the files, given as paths to their line counts, with the
    lines of each, in path order. A directory or `<dir>/*` is a unit only when it holds
    none of the tracked files outside the given ones."""
    total: Counter[str] = Counter()
    files: dict[str, list[str]] = {}
    children: dict[str, set[str]] = {}
    for path, count in lines.items():
        parent = PurePosixPath(path).parent
        files.setdefault(str(parent), []).append(path)
        for d in (parent, *parent.parents):
            total[str(d)] += count
            if d != d.parent:
                children.setdefault(str(d.parent), set()).add(str(d))
    mixed: set[str] = set()
    mixed_own: set[str] = set()
    for path in tracked:
        if path not in lines:
            parent = PurePosixPath(path).parent
            mixed_own.add(str(parent))
            mixed.update(str(d) for d in (parent, *parent.parents))

    def split(d: str) -> list[tuple[str, int]]:
        if d != "." and total[d] <= max_lines and d not in mixed:
            return [(d, total[d])]
        own = sorted(files.get(d, ()))
        held = sum(lines[f] for f in own)
        if held > max_lines or d in mixed_own:
            out = [(f, lines[f]) for f in own]
        else:
            out = [(f"{d}/*", held)] if own else []
        for child in sorted(children.get(d, ())):
            out += split(child)
        return out

    return split(".")


def _tracked(root: Path, pathspecs: list[str]) -> list[str]:
    listed = subprocess.run(
        ["git", "-C", str(root), "ls-files", "-z", "--", *pathspecs],
        check=True,
        capture_output=True,
    ).stdout.decode()
    return [p for p in listed.split("\0") if p]


def _count_lines(root: Path, paths: list[str]) -> dict[str, int]:
    lines = {}
    for path in filter(_source, paths):
        if any(fnmatch(path, t) for t in TESTS):
            continue
        with (root / path).open("rb") as f:
            head = [f.readline() for _ in range(_HEAD_LINES)]
            if any(GENERATED_MARK in line for line in head):
                continue
            lines[path] = sum(1 for line in head if line) + sum(1 for _ in f)
    return lines


# The most jobs GitHub runs from one matrix.
MAX_MATRIX = 256


def pack(units: list[tuple[str, int]], max_lines: int) -> list[list[tuple[str, int]]]:
    """Returns the units in order, packed into slices of at most `max_lines` lines. A
    unit over the limit is a slice of its own."""
    packed: list[list[tuple[str, int]]] = []
    held = 0
    for unit in units:
        if not packed or held + unit[1] > max_lines:
            packed.append([])
            held = 0
        packed[-1].append(unit)
        held += unit[1]
    return packed


def weekday(area: str, unit: str) -> int:
    """Returns the weekday of a unit, which a change in line counts never moves."""
    digest = hashlib.sha256(f"{area}:{unit}".encode()).digest()
    return int.from_bytes(digest[:8], "big") % 7


def week(
    areas: dict[str, list[tuple[str, int]]], max_lines: int
) -> list[dict[str, Any]]:
    """Returns every slice of the areas, by area and weekday. Each unit runs on its own
    weekday, and the units of an area and weekday pack into slices."""
    out: list[dict[str, Any]] = []
    for area, units in areas.items():
        for day in range(7):
            mine = [u for u in units if weekday(area, u[0]) == day]
            for i, held in enumerate(pack(mine, max_lines)):
                out.append(
                    {
                        "id": f"{area}-{day}-{i + 1}",
                        "area": area,
                        "day": day,
                        "units": [u for u, _ in held],
                        "lines": [n for _, n in held],
                    }
                )
    return out


def unfinished(
    previous: dict[str, Any] | None, progress: Mapping[str, Progress | None]
) -> list[dict[str, Any]]:
    """Returns each slice of the previous plan with the units its run did not finish,
    from the progress of each slice by ID."""
    if previous is None:
        return []
    out = []
    for s in previous.get("slices", []):
        p = progress.get(s["id"])
        done = set(p.run_done) if p and p.run == previous.get("run") else set()
        kept = [i for i, u in enumerate(s["units"]) if u not in done]
        if kept:
            units = [s["units"][i] for i in kept]
            out.append({**s, "units": units, "lines": [s["lines"][i] for i in kept]})
    return out


def days(today: date, last: date | None) -> list[int]:
    """Returns the weekdays to plan on `today`, when the last plan was on `last`: each
    day after `last`, oldest first, up to a week, and at least `today`."""
    missed = 1 if last is None else min(max((today - last).days, 1), 7)
    return [
        (today - timedelta(days=k)).isoweekday() % 7 for k in reversed(range(missed))
    ]


def plan(
    slices_of_week: list[dict[str, Any]],
    weekdays: list[int],
    waiting: list[dict[str, Any]],
    limit: int,
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Returns the slices that run, and the slices left for the next run. The waiting
    slices (left over or unfinished) come first, then the slices of the weekdays in
    order. A slice listed twice keeps its first place and its whole units."""
    queue: dict[str, dict[str, Any]] = {}
    for s in waiting:
        queue.setdefault(s["id"], s)
    for day in weekdays:
        for s in slices_of_week:
            if s["day"] == day:
                queue[s["id"]] = s
    ordered = list(queue.values())
    if limit > MAX_MATRIX:
        raise ValueError(f"{limit} slices are more than {MAX_MATRIX} matrix jobs")
    return ordered[:limit], ordered[limit:]


def _load_json(path: Path) -> dict[str, Any] | None:
    try:
        raw = json.loads(path.read_text())
    except (OSError, ValueError):
        return None
    return raw if isinstance(raw, dict) else None


def read_run(
    directory: Path,
) -> tuple[dict[str, Any] | None, dict[str, Progress | None]]:
    """Returns the plan of a bug hunt run in the directory, and the progress of each of
    its slices by ID."""
    saved = _load_json(directory / "bug-hunt-plan/plan.json")
    progress = {}
    for s in saved.get("slices", []) if saved else []:
        name = f"progress-bug-hunt-{s['id']}/progress.json"
        progress[s["id"]] = load(directory / name)
    return saved, progress


# The step of an agent job that runs the agent.
AGENT_STEP = "Run the agent"
# The step that takes the seat of a stopped agent job out of the pool, and what stopped
# the job.
STOPS = {
    "Leave the pool until the usage limit resets": "at a usage limit",
    "Leave the pool until a person renews the login": "when Claude rejected the login",
}
_PASSED = {None, "success", "skipped", "neutral"}
_SLICE_JOB = re.compile(r"^Agent \((.+?)\)")


def _plural(n: int, word: str) -> str:
    return f"{n} {word}" if n == 1 else f"{n} {word}s"


def bot_line(count: int) -> str:
    """Returns the one line that counts the review/bot PRs."""
    if count == 1:
        return "1 review/bot PR merges on its own."
    return f"{count} review/bot PRs merge on their own."


def waiting_line(links: list[str]) -> str:
    """Returns the line that links the open review/human PRs an earlier post of the run
    listed."""
    verb = "waits" if len(links) == 1 else "wait"
    return f"{len(links)} more from an earlier post still {verb}: {', '.join(links)}"


def read_posted(directory: Path | None) -> set[int]:
    """Returns the PR numbers that the earlier posts of the run listed, from the JSON
    lists of numbers in the directory. A missing or bad file lists none."""
    posted: set[int] = set()
    for path in sorted(directory.rglob("*.json")) if directory else []:
        try:
            raw = json.loads(path.read_text())
        except (OSError, ValueError):
            continue
        if isinstance(raw, list):
            posted.update(n for n in raw if isinstance(n, int))
    return posted


def review_prs(
    prs: list[dict[str, Any]], posted: set[int]
) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Returns the review/human PRs that no earlier post listed, and the open ones that
    an earlier post listed."""
    human = [
        p for p in prs if "review/human" in {lb["name"] for lb in p.get("labels", [])}
    ]
    new = [p for p in human if p["number"] not in posted]
    waiting = [p for p in human if p not in new and p.get("state") == "OPEN"]
    return new, waiting


def _esc(text: str) -> str:
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def failed_jobs(jobs: list[dict[str, Any]]) -> dict[str, list[str]]:
    """Returns the failed jobs, each as its slice ID (or job name) and the step that
    failed, grouped by where that step is relative to the agent step. A job in STOPS is
    grouped by its cause, with no step. A job that is still running has no conclusion,
    so it is not failed."""
    groups: dict[str, list[str]] = {}
    for job in jobs:
        if job.get("conclusion") in _PASSED:
            continue
        name = str(job.get("name", ""))
        match = _SLICE_JOB.match(name)
        label = match.group(1) if match else name
        steps = job.get("steps") or []
        passed = {s.get("name") for s in steps if s.get("conclusion") == "success"}
        stop = next((cause for step, cause in STOPS.items() if step in passed), None)
        if stop is not None:
            groups.setdefault(stop, []).append(label)
            continue
        failed = next((s for s in steps if s.get("conclusion") not in _PASSED), None)
        if failed is None:
            failed = next((s for s in steps if s.get("status") != "completed"), None)
        agent = next((s for s in steps if s.get("name") == AGENT_STEP), None)
        if failed is None:
            where, step = "", str(job.get("conclusion"))
        else:
            step = str(failed.get("name"))
            if agent is None:
                where = ""
            elif failed["number"] < agent["number"]:
                where = "before the agent step"
            elif failed["number"] == agent["number"]:
                where = "in the agent step"
            else:
                where = "after the agent step"
        groups.setdefault(where, []).append(f"{label} ({step})")
    return groups


def summary(
    saved: dict[str, Any] | None,
    progress: Mapping[str, Progress | None],
    prs: list[dict[str, Any]],
    jobs: list[dict[str, Any]],
    run_url: str,
    posted: set[int] | None = None,
) -> str:
    """Returns the Slack text of a bug hunt run: what it left for the next run, the
    jobs that failed, one line per PR it opened that needs a person, by review tier,
    and one line that counts its review/bot PRs. The review/human PRs in `posted`,
    which an earlier post of the run listed, share one line."""
    notes = (
        []
        if saved is not None
        else ["The plan and progress of the run could not be read."]
    )
    left = unfinished(saved, progress)
    if left:
        units = sum(len(s["units"]) for s in left)
        ids = ", ".join(s["id"] for s in left)
        notes.append(
            f"{_plural(len(left), 'slice')} left {_plural(units, 'unit')} "
            f"for the next run: {ids}."
        )
    waiting = (saved or {}).get("left", [])
    if waiting:
        verb = "waits" if len(waiting) == 1 else "wait"
        notes.append(f"{_plural(len(waiting), 'more slice')} {verb} for the next run.")
    order = ["before the agent step", "in the agent step", "after the agent step", ""]
    order += STOPS.values()
    groups = failed_jobs(jobs)
    for where in sorted(groups, key=order.index):
        named = groups[where]
        verb = "stopped" if where in STOPS.values() else "failed"
        text = f"{_plural(len(named), 'job')} {verb}"
        notes.append(f"{text} {where}: " if where else f"{text}: ")
        notes[-1] += ", ".join(named) + "."
    if any(where in STOPS.values() for where in groups):
        notes.append("To run the work again, rerun the failed jobs of the run.")
    status = " ".join(notes) if notes else "Every slice finished."

    def line(pr: dict[str, Any]) -> str:
        return f"• <{pr['url']}|#{pr['number']}> {_esc(pr['title'])}"

    def tiers(pr: dict[str, Any]) -> set[str]:
        return {lb["name"] for lb in pr.get("labels", [])}

    new, waiting = review_prs(prs, posted or set())
    bot = [p for p in prs if "review/bot" in tiers(p)]
    none = [p for p in prs if not any(t.startswith("review/") for t in tiers(p))]
    out = [
        f"*Bug hunt*: {_plural(len(prs), 'PR')} opened. {status} <{run_url}|Run>",
        "Label - Classify can still raise a tier. A review/human PR asks for a review"
        " once it is ready.",
    ]
    if new or waiting:
        out += ["", "*Needs your review*", *map(line, new)]
    if waiting:
        links = [f"<{p['url']}|#{p['number']}>" for p in waiting]
        out.append(waiting_line(links))
    if none:
        out += ["", "*No tier label*", *map(line, none)]
    if bot:
        out += ["", bot_line(len(bot))]
    return "\n".join(out)


def step_summary(prs: list[dict[str, Any]]) -> str:
    """Returns the step summary of a bug hunt run in Markdown: every PR it opened, with
    its review tier."""
    out = ["# Bug hunt", ""]
    for pr in prs:
        tier = next(
            (
                lb["name"]
                for lb in pr.get("labels", [])
                if lb["name"].startswith("review/")
            ),
            "no tier",
        )
        out.append(f"- [#{pr['number']}]({pr['url']}) {pr['title']} ({tier})")
    if not prs:
        out.append("No PRs opened.")
    return "\n".join(out) + "\n"


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    fetch_parser = commands.add_parser("fetch")
    fetch_parser.add_argument("artifact")
    fetch_parser.add_argument("dir", type=Path)
    fetch_parser.add_argument("--repo", default="synnaxlabs/synnax")
    start_parser = commands.add_parser("start")
    start_parser.add_argument("--previous", type=Path)
    start_parser.add_argument("--units", type=Path)
    start_parser.add_argument("--root", type=Path, default=Path("."))
    start_parser.add_argument("--flat", action="store_true")
    merge_parser = commands.add_parser("merge")
    merge_parser.add_argument("--previous", type=Path, required=True)
    merge_parser.add_argument("--current", type=Path, required=True)
    merge_parser.add_argument("--out", type=Path, required=True)
    merge_parser.add_argument("--run", default="")
    merge_parser.add_argument("--root", type=Path, default=Path("."))
    commands.add_parser("packages")
    plan_parser = commands.add_parser("plan")
    plan_parser.add_argument("--areas", type=Path, required=True)
    plan_parser.add_argument("--date", type=date.fromisoformat, required=True)
    plan_parser.add_argument("--previous", type=Path)
    plan_parser.add_argument("--run", default="")
    plan_parser.add_argument("--out", type=Path)
    plan_parser.add_argument("--max-lines", type=int, default=5_000)
    plan_parser.add_argument("--limit", type=int, default=70)
    plan_parser.add_argument("--root", type=Path, default=Path("."))
    summary_parser = commands.add_parser("summary")
    summary_parser.add_argument("--dir", type=Path, required=True)
    summary_parser.add_argument("--prs", type=Path, required=True)
    summary_parser.add_argument("--jobs", type=Path, required=True)
    summary_parser.add_argument("--run-url", required=True)
    summary_parser.add_argument("--posted", type=Path)
    summary_parser.add_argument("--record", type=Path)
    summary_parser.add_argument("--summary", type=Path)
    args = parser.parse_args()
    if args.command == "summary":
        saved, progress = read_run(args.dir)
        prs = json.loads(args.prs.read_text())
        jobs = json.loads(args.jobs.read_text())
        posted = read_posted(args.posted)
        print(summary(saved, progress, prs, jobs, args.run_url, posted))
        if args.record:
            new, _ = review_prs(prs, posted)
            args.record.write_text(json.dumps([p["number"] for p in new]))
        if args.summary:
            with args.summary.open("a") as f:
                f.write(step_summary(prs))
        return
    if args.command == "plan":
        tracked = _count_lines(args.root, _tracked(args.root, []))
        areas = {}
        for area, specs in json.loads(args.areas.read_text()).items():
            paths = [p for p in _tracked(args.root, specs) if p in tracked]
            lines = {p: tracked[p] for p in paths}
            areas[area] = slices(lines, args.max_lines, tracked)
        previous, progress = None, {}
        if args.previous is not None:
            previous, progress = read_run(args.previous)
        waiting = [*(previous or {}).get("left", []), *unfinished(previous, progress)]
        last = None
        if previous is not None:
            try:
                last = date.fromisoformat(previous.get("date", ""))
            except (TypeError, ValueError):
                last = None
        weekdays = days(args.date, last)
        try:
            matrix, left = plan(
                week(areas, args.max_lines), weekdays, waiting, args.limit
            )
        except ValueError as e:
            sys.exit(str(e))
        if args.out is not None:
            args.out.parent.mkdir(parents=True, exist_ok=True)
            saved = {
                "run": args.run,
                "date": args.date.isoformat(),
                "slices": matrix,
                "left": left,
            }
            args.out.write_text(json.dumps(saved))
        print(json.dumps(matrix, separators=(",", ":")))
        return
    if args.command == "packages":
        for package in packages(sys.stdin.read()):
            print(package)
        return
    if args.command == "fetch":
        sys.exit(0 if fetch(args.artifact, args.dir, args.repo) else 1)
    if args.command == "merge":
        merged = merge(load(args.previous), load(args.current), args.root, args.run)
        if merged is not None:
            text = json.dumps(asdict(merged))
            args.out.parent.mkdir(parents=True, exist_ok=True)
            partial = args.out.with_name(f"{args.out.name}.partial")
            partial.write_text(text)
            partial.replace(args.out)
        return
    units = None
    if args.units is not None:
        units = [u.strip() for u in args.units.read_text().splitlines() if u.strip()]
    for entry in start(load(args.previous), args.root, units, flat=args.flat):
        print(entry)


if __name__ == "__main__":
    main()
