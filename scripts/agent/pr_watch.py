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

Usage: python3 scripts/agent/pr_watch.py [--once]
       python3 scripts/agent/pr_watch.py install [--dry-run]

It reads the PRs of `fleet/*.json`, reads their state with pr_board.py, and appends
one JSON line per change to `events/<fleet>.jsonl`, all in SYNNAX_AGENT_CACHE (default
~/.cache/synnax-agent). The changes are a new review or requested change, new review
threads, a new Sedosaur score of the head, a CI failure, a conflict, a dequeue, a PR
that became ready, a merge, and a close. A PR seen the first time gives no event, and a
PR that merged or closed is not read again.

GitHub events drive it: one `gh event listen --follow` per watched PR, on a
subscription it reuses or makes, renews before the 24 hour expiry, and deletes when the
PR leaves every fleet. Each event, and each attach of a listener, reads that PR again,
past the cache. A full poll every 15 minutes catches the queue (which sends no event)
and events lost in a reconnect. When GitHub refuses subscriptions, it polls every 3
minutes instead, and says so in each events file with a `watch_mode` line.

launchd keeps it running. --once polls one time and exits. `install` writes the
launchd agent from `com.synnaxlabs.pr-watch.plist` and loads it; --dry-run prints the
agent only.
"""

import argparse
import calendar
import fcntl
import json
import os
import selectors
import signal
import subprocess
import sys
import time
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path
from typing import Any

# Run as a script, the agent package is not on the path yet.
if not __package__:
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from agent import pr_events
from agent.fleet import events_path, fleets
from agent.pr_board import (
    MAX_AGE,
    URL,
    Cache,
    Transient,
    board,
    cache_root,
    gh_query,
    with_backoff,
)

FULL_POLL = 900.0
FALLBACK_POLL = 180.0
RECONCILE = 60.0
# A subscription that expires within RENEW seconds is replaced.
RENEW = 3600.0
# After a refusal, subscriptions are tried again after RETRY seconds.
RETRY = 3600.0
LIFETIME = 24 * 3600.0
LABEL = "com.synnaxlabs.pr-watch"
TEMPLATE = Path(__file__).with_name(f"{LABEL}.plist")
DONE = ("merged", "closed")

# Reads the summaries of PRs, from a cache entry newer than the given seconds.
Read = Callable[[list[int], float], list[dict[str, Any]]]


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

    def _board(self, numbers: list[int], max_age: float) -> list[dict[str, Any]]:
        cache = Cache(self.root, clock=self.clock)
        query = with_backoff(gh_query, sleep=self.sleep)
        return board(
            numbers, query=query, cache=cache, max_age=max_age, sleep=self.sleep
        )

    def _watched(self) -> list[tuple[str, dict[str, Any], list[int]]]:
        watched = []
        for fleet in fleets(self.root):
            seen = self._seen(fleet["name"])
            live = [
                n for n in fleet["prs"] if seen.get(str(n), {}).get("state") not in DONE
            ]
            watched.append((fleet["name"], seen, live))
        return watched

    def live(self) -> set[int]:
        """The PRs of every fleet that have not merged or closed."""
        return {n for _, _, live in self._watched() for n in live}

    def poll(self, only: set[int] | None = None, max_age: float = MAX_AGE) -> int:
        """Reads the watched PRs, or those of them in only, and appends the changes.
        Returns the number of events."""
        watched = [
            (name, seen, [n for n in live if only is None or n in only])
            for name, seen, live in self._watched()
        ]
        numbers = sorted({n for _, _, live in watched for n in live})
        if not numbers:
            return 0
        # A stale summary or an error row comes while GitHub fails: no news.
        summaries = {
            s["number"]: s
            for s in self.read(numbers, max_age)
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

    def notice(self, detail: str) -> None:
        """Appends a `watch_mode` line, about the watcher itself, to every events
        file."""
        line = json.dumps({"time": self._now(), "type": "watch_mode", "detail": detail})
        for fleet in fleets(self.root):
            self._append(fleet["name"], [line])

    def _now(self) -> str:
        return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(self.clock()))

    def _line(self, s: dict[str, Any], type: str, detail: str) -> str:
        return json.dumps(
            {
                "time": self._now(),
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

    def poll_logged(
        self, only: set[int] | None = None, max_age: float = MAX_AGE
    ) -> bool:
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
                self.poll(only, max_age)
            except (Transient, RuntimeError, subprocess.SubprocessError) as e:
                print(f"poll failed: {e}", file=sys.stderr)
                return False
        return True


@dataclass
class Listener:
    """A `gh event listen` process on the subscription of one PR."""

    sub: str
    expires: float
    proc: subprocess.Popen[str]


class Supervisor:
    """Runs a listener per watched PR and reads a PR again on each of its events. A
    full poll runs every FULL_POLL seconds, or every FALLBACK_POLL seconds while GitHub
    refuses subscriptions."""

    def __init__(
        self, watcher: Watcher, *, clock: Callable[[], float] = time.time
    ) -> None:
        self.watcher = watcher
        self.clock = clock
        self.listeners: dict[int, Listener] = {}
        self.selector = selectors.DefaultSelector()
        self.pending: set[int] = set()
        self.refused: str | None = None
        self.retry_at = 0.0
        self.next_poll = 0.0
        self.next_reconcile = 0.0

    def step(self, timeout: float) -> None:
        """Does what is due, then waits up to timeout seconds for events."""
        now = self.clock()
        if now >= self.next_reconcile:
            self.reconcile()
            self.next_reconcile = now + RECONCILE
        if now >= self.next_poll:
            self.watcher.poll_logged()
            self.next_poll = now + (FALLBACK_POLL if self.refused else FULL_POLL)
        self._read(timeout)
        if self.pending:
            only, self.pending = self.pending, set()
            self.watcher.poll_logged(only, max_age=0)

    def reconcile(self) -> None:
        """Starts a listener for each live PR, restarts one that exited, renews one
        that expires soon, and stops one whose PR left every fleet or closed."""
        now = self.clock()
        live = self.watcher.live()
        for n, listener in list(self.listeners.items()):
            if n not in live or listener.expires - now < RENEW:
                self._stop(n, delete=True)
            elif listener.proc.poll() is not None:
                self._stop(n, delete=False)
        new = sorted(live - set(self.listeners))
        if not new or (self.refused and now < self.retry_at):
            return
        try:
            subs = pr_events.subscriptions()
            for n in new:
                url = f"{URL}{n}"
                sub = pr_events.find(subs, url)
                if sub and _unix(sub["expiresAt"]) - now >= RENEW:
                    self._start(n, sub["id"], _unix(sub["expiresAt"]))
                    continue
                if sub:
                    pr_events.delete(sub["id"])
                self._start(n, pr_events.create(url), now + LIFETIME)
        except (pr_events.Refused, subprocess.SubprocessError, OSError) as e:
            if self.refused is None:
                self.watcher.notice(
                    f"event subscriptions refused ({e}); polling every 3 minutes"
                )
            self.refused = str(e)
            self.retry_at = now + RETRY
            self.next_poll = min(self.next_poll, now + FALLBACK_POLL)
            return
        if self.refused is not None:
            self.refused = None
            self.watcher.notice("events on; full poll every 15 minutes")

    def _start(self, n: int, sub: str, expires: float) -> None:
        proc = pr_events.listen(sub)
        self.listeners[n] = Listener(sub, expires, proc)
        for stream in (proc.stdout, proc.stderr):
            if stream is not None:
                self.selector.register(stream, selectors.EVENT_READ, (n, stream))

    def _stop(self, n: int, *, delete: bool) -> None:
        listener = self.listeners.pop(n)
        for stream in (listener.proc.stdout, listener.proc.stderr):
            if stream is not None and _registered(self.selector, stream):
                self.selector.unregister(stream)
        listener.proc.terminate()
        try:
            listener.proc.wait(5)
        except subprocess.TimeoutExpired:
            listener.proc.kill()
            listener.proc.wait()
        for stream in (listener.proc.stdout, listener.proc.stderr):
            if stream is not None:
                stream.close()
        if delete:
            pr_events.delete(listener.sub)

    def _read(self, timeout: float) -> None:
        if not self.selector.get_map():
            time.sleep(timeout)
            return
        # An event, or a status line on stderr when the stream attaches, both mean
        # the PR must be read again.
        for key, _ in self.selector.select(timeout):
            n, stream = key.data
            if stream.readline():
                self.pending.add(n)
            else:
                self.selector.unregister(stream)

    def close(self) -> None:
        """Stops every listener and keeps the subscriptions for the next start."""
        for n in list(self.listeners):
            self._stop(n, delete=False)

    def run(self) -> None:
        """Runs until SIGTERM, as the only supervisor."""
        root = self.watcher.root
        root.mkdir(parents=True, exist_ok=True)
        with (root / "supervisor.lock").open("w") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                print("another watcher runs", file=sys.stderr)
                return
            signal.signal(signal.SIGTERM, _exit)
            try:
                while True:
                    self.step(5.0)
            finally:
                self.close()


def _exit(*_: Any) -> None:
    raise SystemExit(0)


def _registered(selector: selectors.BaseSelector, stream: Any) -> bool:
    try:
        selector.get_key(stream)
    except KeyError:
        return False
    return True


def _unix(iso: str) -> float:
    """Seconds since the epoch of a UTC time such as 2026-12-10T06:30:35.2310Z."""
    return float(calendar.timegm(time.strptime(iso[:19], "%Y-%m-%dT%H:%M:%S")))


def plist(
    *,
    python: str = sys.executable,
    script: Path | None = None,
    path: str | None = None,
    root: Path | None = None,
) -> str:
    """The launchd agent that keeps the supervisor running."""
    root = root or cache_root()
    script = script or Path(__file__).resolve()
    values = {
        "@LABEL@": LABEL,
        "@PYTHON@": python,
        "@SCRIPT@": str(script),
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
    a = parser.parse_args(args)
    watcher = Watcher()
    if a.once:
        return 0 if watcher.poll_logged() else 1
    Supervisor(watcher).run()
    return 0


if __name__ == "__main__":
    sys.exit(main())
