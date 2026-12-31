#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Keeps the state of a session outside /tmp, so a restarted session can pick it up:
the PRs it owns, the agents it started, and the decisions it waits on.

Usage: python3 scripts/agent/fleet.py NAME COMMAND ...
    add-pr N [N ...]          watch these PRs
    remove-pr N [N ...]       stop watching them
    add-agent ID --task TEXT [--worktree PATH] [--branch NAME]
    remove-agent ID
    decision add TEXT         record a question for the user; prints its id
    decision resolve ID [--note TEXT]
    show [--json]             print the state, the events file, and the watch command
python3 scripts/agent/fleet.py list

The state is `fleet/NAME.json` in SYNNAX_AGENT_CACHE (default ~/.cache/synnax-agent).
pr_watch.py appends the changes of its PRs to `events/NAME.jsonl`.
"""

import argparse
import fcntl
import json
import os
import re
import sys
import time
from collections.abc import Callable, Iterator
from contextlib import contextmanager
from pathlib import Path
from typing import Any

# Run as a script, the agent package is not on the path yet.
if not __package__:
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from agent.pr_board import cache_root

NAME = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$")


def fleet_dir(root: Path | None = None) -> Path:
    return (root or cache_root()) / "fleet"


def events_path(name: str, root: Path | None = None) -> Path:
    """The file pr_watch.py appends the events of fleet name to."""
    return (root or cache_root()) / "events" / f"{name}.jsonl"


def load(path: Path) -> dict[str, Any]:
    """Reads a fleet file, or an empty fleet named after it when it is missing."""
    try:
        fleet: dict[str, Any] = json.loads(path.read_text())
    except FileNotFoundError:
        fleet = {}
    fleet.setdefault("name", path.stem)
    fleet.setdefault("prs", [])
    fleet.setdefault("agents", [])
    fleet.setdefault("decisions", [])
    return fleet


def fleets(root: Path | None = None) -> list[dict[str, Any]]:
    """Every fleet, sorted by name."""
    return [load(p) for p in sorted(fleet_dir(root).glob("*.json"))]


class Fleet:
    """One fleet file, changed under a lock so parallel sessions and the watcher do
    not lose each other's writes."""

    def __init__(
        self,
        name: str,
        *,
        root: Path | None = None,
        clock: Callable[[], float] = time.time,
    ) -> None:
        if not NAME.match(name):
            raise ValueError(f"bad fleet name {name!r}: use letters, digits, . _ -")
        self.name = name
        self.path = fleet_dir(root) / f"{name}.json"
        self.clock = clock

    def read(self) -> dict[str, Any]:
        return load(self.path)

    @contextmanager
    def edit(self) -> Iterator[dict[str, Any]]:
        """Yields the fleet to change, then writes it."""
        self.path.parent.mkdir(parents=True, exist_ok=True)
        with self.path.with_suffix(".lock").open("w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            fleet = self.read()
            yield fleet
            fleet["updated_at"] = _iso(self.clock())
            tmp = self.path.with_suffix(f".{os.getpid()}.tmp")
            tmp.write_text(json.dumps(fleet, indent=2) + "\n")
            tmp.replace(self.path)

    def add_prs(self, numbers: list[int]) -> None:
        if bad := [n for n in numbers if n < 1]:
            raise ValueError(f"bad PR numbers {bad}: a PR number is 1 or more")
        with self.edit() as f:
            f["prs"] = sorted(set(f["prs"]) | set(numbers))

    def remove_prs(self, numbers: list[int]) -> None:
        with self.edit() as f:
            f["prs"] = [n for n in f["prs"] if n not in numbers]

    def add_agent(
        self, id: str, task: str, *, worktree: str | None, branch: str | None
    ) -> None:
        with self.edit() as f:
            f["agents"] = [a for a in f["agents"] if a["id"] != id]
            f["agents"].append(
                {
                    "id": id,
                    "task": task,
                    "worktree": worktree,
                    "branch": branch,
                    "started_at": _iso(self.clock()),
                }
            )

    def remove_agent(self, id: str) -> None:
        with self.edit() as f:
            f["agents"] = [a for a in f["agents"] if a["id"] != id]

    def add_decision(self, text: str) -> int:
        with self.edit() as f:
            id = max((d["id"] for d in f["decisions"]), default=0) + 1
            f["decisions"].append(
                {
                    "id": id,
                    "text": text,
                    "opened_at": _iso(self.clock()),
                    "resolved_at": None,
                    "note": None,
                }
            )
        return id

    def resolve_decision(self, id: int, note: str | None) -> None:
        with self.edit() as f:
            for d in f["decisions"]:
                if d["id"] == id:
                    d["resolved_at"] = _iso(self.clock())
                    d["note"] = note
                    return
            raise KeyError(f"no decision {id} in fleet {self.name}")


def _number(text: str) -> int:
    n = int(text)
    if n < 1:
        raise argparse.ArgumentTypeError(f"bad PR number {n}: use 1 or more")
    return n


def _iso(t: float) -> str:
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(t))


def render(fleet: dict[str, Any], root: Path | None = None) -> str:
    """The fleet as text, with the command that watches its events."""
    events = events_path(fleet["name"], root)
    prs = " ".join(f"#{n}" for n in fleet["prs"]) or "none"
    lines = [f"Fleet {fleet['name']}", f"PRs: {prs}", "Agents:"]
    lines += [
        f"- {a['id']}: {a['task']}"
        + (f" ({a['branch']})" if a.get("branch") else "")
        + (f" in {a['worktree']}" if a.get("worktree") else "")
        for a in fleet["agents"]
    ] or ["- none"]
    open_ = [d for d in fleet["decisions"] if d["resolved_at"] is None]
    lines.append("Open decisions:")
    lines += [f"- {d['id']}: {d['text']}" for d in open_] or ["- none"]
    lines.append(f"Events: {events}")
    lines.append(f"Watch: tail -n 0 -F {events}")
    return "\n".join(lines) + "\n"


def main(argv: list[str] | None = None) -> int:
    args = sys.argv[1:] if argv is None else argv
    if args == ["list"]:
        for f in fleets():
            print(f"{f['name']}: {len(f['prs'])} PRs, {len(f['agents'])} agents")
        return 0
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("name")
    sub = parser.add_subparsers(dest="command", required=True)
    for command in ("add-pr", "remove-pr"):
        sub.add_parser(command).add_argument("numbers", nargs="+", type=_number)
    agent = sub.add_parser("add-agent")
    agent.add_argument("id")
    agent.add_argument("--task", required=True)
    agent.add_argument("--worktree")
    agent.add_argument("--branch")
    sub.add_parser("remove-agent").add_argument("id")
    decision = sub.add_parser("decision").add_subparsers(dest="action", required=True)
    decision.add_parser("add").add_argument("text")
    resolve = decision.add_parser("resolve")
    resolve.add_argument("id", type=int)
    resolve.add_argument("--note")
    sub.add_parser("show").add_argument("--json", action="store_true")
    a = parser.parse_args(args)
    try:
        fleet = Fleet(a.name)
    except ValueError as e:
        parser.error(str(e))
    if a.command == "add-pr":
        fleet.add_prs(a.numbers)
    elif a.command == "remove-pr":
        fleet.remove_prs(a.numbers)
    elif a.command == "add-agent":
        fleet.add_agent(a.id, a.task, worktree=a.worktree, branch=a.branch)
    elif a.command == "remove-agent":
        fleet.remove_agent(a.id)
    elif a.command == "decision" and a.action == "add":
        print(fleet.add_decision(a.text))
    elif a.command == "decision":
        try:
            fleet.resolve_decision(a.id, a.note)
        except KeyError as e:
            print(e.args[0], file=sys.stderr)
            return 1
    elif a.json:
        print(json.dumps(fleet.read(), indent=2))
    else:
        print(render(fleet.read()), end="")
    return 0


if __name__ == "__main__":
    sys.exit(main())
