#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Watches the PRs of every fleet outside any Claude session, and appends each change
to the events file of the fleet. A session watches its own events file with one
`tail -n 0 -F`, instead of writing its own watcher.

Usage: python3 scripts/agent/pr_watch.py [--once] [--interval SECONDS]
       python3 scripts/agent/pr_watch.py install [--dry-run]

It reads the PRs of `fleet/*.json`, reads their state with pr_board.py, and appends
one JSON line per change to `events/<fleet>.jsonl`, all in SYNNAX_AGENT_CACHE (default
~/.cache/synnax-agent). The changes are a new review or requested change, new review
threads, a new Sedosaur score of the head, a CI failure, a conflict, a dequeue, a PR
that became ready, a merge, and a close. A PR seen the first time gives no event, and a
PR that merged or closed is not read again.

launchd runs it with --once every 3 minutes. `install` writes the launchd agent from
`com.synnaxlabs.pr-watch.plist` and loads it; --dry-run prints the agent only.
"""

import argparse
import fcntl
import json
import os
import subprocess
import sys
import time
from collections.abc import Callable
from pathlib import Path
from typing import Any

# Run as a script, the agent package is not on the path yet.
if not __package__:
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from agent.fleet import events_path, fleets
from agent.pr_board import (
    Cache,
    Transient,
    board,
    cache_root,
    gh_query,
    with_backoff,
)

INTERVAL = 180.0
LABEL = "com.synnaxlabs.pr-watch"
TEMPLATE = Path(__file__).with_name(f"{LABEL}.plist")
DONE = ("merged", "closed")

Read = Callable[[list[int]], list[dict[str, Any]]]


def events(old: dict[str, Any], new: dict[str, Any]) -> list[tuple[str, str]]:
    """The changes from one summary of a PR to the next, as (type, detail)."""
    out: list[tuple[str, str]] = []
    if new["merged"] and not old["merged"]:
        return [("merged", "merged")]
    if new["state"] == "closed" and old["state"] != "closed":
        return [("closed", "closed without a merge")]
    if old["queued"] and not new["queued"]:
        out.append(("dequeued", "left the merge queue without a merge"))
    if new["conflicts"] and not old["conflicts"]:
        out.append(("conflict", f"conflicts with {new['base']}"))
    ci = new["checks"]
    if ci["ci"] == "fail" and old["checks"]["ci"] != "fail":
        names = ", ".join(ci["failed"][:5]) or "OK"
        out.append(("ci_failed", f"CI failed: {names}"))
    sed, was = new["sedosaur"], old["sedosaur"]
    if sed["on_head"] and (sed["score"], sed["sha"]) != (was["score"], was["sha"]):
        out.append(("score", f"Sedosaur {sed['score']}/5 on {sed['sha'][:7]}"))
    approved = set(new["approvals"]) - set(old["approvals"])
    out += [("review", f"{login} approved") for login in sorted(approved)]
    asked = set(new["changes_requested"]) - set(old["changes_requested"])
    out += [("review", f"{login} requested changes") for login in sorted(asked)]
    if new["threads"] > old["threads"]:
        out.append(("threads", f"{new['threads']} open review threads"))
    if new["ready"] and not old["ready"]:
        out.append(("ready", "ready: " + _ready(new)))
    return out


def _ready(s: dict[str, Any]) -> str:
    if s["tier"] == "review/human":
        return "needs a human review"
    return "the bot queues it"


class Watcher:
    """Polls the PRs of every fleet and appends their changes to the fleet's events
    file. The last summary of each PR per fleet is kept in `watch/<fleet>.json`."""

    def __init__(
        self,
        *,
        root: Path | None = None,
        read: Read | None = None,
        clock: Callable[[], float] = time.time,
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        self.root = root or cache_root()
        self.clock = clock
        self.sleep = sleep
        self.read = read or self._board

    def _board(self, numbers: list[int]) -> list[dict[str, Any]]:
        cache = Cache(self.root, clock=self.clock)
        query = with_backoff(gh_query, sleep=self.sleep)
        return board(numbers, query=query, cache=cache, sleep=self.sleep)

    def poll(self) -> int:
        """Reads every watched PR once and appends the changes. Returns the number of
        events."""
        watched = []
        for fleet in fleets(self.root):
            seen = self._seen(fleet["name"])
            live = [
                n for n in fleet["prs"] if seen.get(str(n), {}).get("state") not in DONE
            ]
            watched.append((fleet["name"], seen, live))
        numbers = sorted({n for _, _, live in watched for n in live})
        if not numbers:
            return 0
        # A stale summary or an error row comes while GitHub fails: no news.
        summaries = {
            s["number"]: s
            for s in self.read(numbers)
            if not s.get("stale") and "error" not in s
        }
        count = 0
        for name, seen, live in watched:
            lines = []
            for n in live:
                new = summaries.get(n)
                if new is None:
                    continue
                old = seen.get(str(n))
                if old is not None:
                    lines += [self._line(new, t, d) for t, d in events(old, new)]
                seen[str(n)] = new
            self._append(name, lines)
            self._save(name, seen)
            count += len(lines)
        return count

    def _line(self, s: dict[str, Any], type: str, detail: str) -> str:
        return json.dumps(
            {
                "time": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(self.clock())),
                "pr": s["number"],
                "url": s["url"],
                "type": type,
                "detail": detail,
                "ready": s["ready"],
                "blockers": s["blockers"],
            }
        )

    def _seen(self, name: str) -> dict[str, dict[str, Any]]:
        try:
            seen: dict[str, dict[str, Any]] = json.loads(self._state(name).read_text())
        except (OSError, ValueError):
            return {}
        return seen

    def _state(self, name: str) -> Path:
        return self.root / "watch" / f"{name}.json"

    def _save(self, name: str, seen: dict[str, dict[str, Any]]) -> None:
        path = self._state(name)
        path.parent.mkdir(parents=True, exist_ok=True)
        tmp = path.with_suffix(f".{os.getpid()}.tmp")
        tmp.write_text(json.dumps(seen))
        tmp.replace(path)

    def _append(self, name: str, lines: list[str]) -> None:
        if not lines:
            return
        path = events_path(name, self.root)
        path.parent.mkdir(parents=True, exist_ok=True)
        with path.open("a") as f:
            f.write("".join(line + "\n" for line in lines))

    def run(self, interval: float = INTERVAL) -> None:
        """Polls forever. A failed poll is logged and tried again next time."""
        while True:
            self.poll_logged()
            self.sleep(interval)

    def poll_logged(self) -> bool:
        """Polls once under a lock, so two watchers never append the same event.
        Returns false when the poll failed or another watcher held the lock."""
        self.root.mkdir(parents=True, exist_ok=True)
        with (self.root / "watch.lock").open("w") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                print("another watcher runs", file=sys.stderr)
                return False
            try:
                self.poll()
            except (Transient, RuntimeError, subprocess.SubprocessError) as e:
                print(f"poll failed: {e}", file=sys.stderr)
                return False
        return True


def plist(
    *,
    python: str = sys.executable,
    script: Path | None = None,
    path: str | None = None,
    root: Path | None = None,
) -> str:
    """The launchd agent that runs one poll every INTERVAL seconds."""
    root = root or cache_root()
    script = script or Path(__file__).resolve()
    values = {
        "@LABEL@": LABEL,
        "@PYTHON@": python,
        "@SCRIPT@": str(script),
        "@INTERVAL@": str(int(INTERVAL)),
        "@PATH@": path if path is not None else os.environ.get("PATH", ""),
        "@CACHE@": str(root),
        "@LOG@": str(root / "watch.log"),
    }
    text = TEMPLATE.read_text()
    for key, value in values.items():
        text = text.replace(key, _xml(value))
    return text


def _xml(text: str) -> str:
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def install(*, dry_run: bool) -> int:
    """Writes the launchd agent to ~/Library/LaunchAgents and loads it."""
    text = plist()
    if dry_run:
        print(text, end="")
        return 0
    target = Path.home() / "Library" / "LaunchAgents" / f"{LABEL}.plist"
    target.parent.mkdir(parents=True, exist_ok=True)
    cache_root().mkdir(parents=True, exist_ok=True)
    domain = f"gui/{os.getuid()}"
    # bootout fails when the agent is not loaded, which is fine.
    subprocess.run(["launchctl", "bootout", f"{domain}/{LABEL}"], check=False)
    target.write_text(text)
    subprocess.run(["launchctl", "bootstrap", domain, str(target)], check=True)
    print(f"loaded {target}")
    return 0


def main(argv: list[str] | None = None) -> int:
    args = sys.argv[1:] if argv is None else argv
    if args[:1] == ["install"]:
        p = argparse.ArgumentParser(prog="pr_watch.py install")
        p.add_argument("--dry-run", action="store_true")
        return install(dry_run=p.parse_args(args[1:]).dry_run)
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--once", action="store_true")
    parser.add_argument("--interval", type=float, default=INTERVAL)
    a = parser.parse_args(args)
    watcher = Watcher()
    if a.once:
        return 0 if watcher.poll_logged() else 1
    watcher.run(a.interval)
    return 0


if __name__ == "__main__":
    sys.exit(main())
