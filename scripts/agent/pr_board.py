#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reads the live state of pull requests in one batched GraphQL query and prints a
board.

Usage: python3 scripts/agent/pr_board.py [N ...] [--mine] [--fleet NAME]
    [--format text|markdown|json] [--max-age SECONDS]

Give PR numbers, --mine for every open PR of the `gh` login, --fleet for the PRs of a
fleet (see fleet.py), or a mix. Each PR gets its state, queue position, base and stack,
conflicts, the CI and required checks of the head, the Sedosaur score and whether it
scored the head, the Review gate, open review threads, the tier label, approvals, and
screenshots for a UI PR. `ready` is true only when every readiness rule holds;
`blockers` names each rule that fails.

Every connection is paged to its end, except the Sedosaur runs: the newest 100 of each
of the last 10 commits, as the Review gate reads 100. Results are cached for --max-age
seconds (default 60) in the `pr` folder of SYNNAX_AGENT_CACHE (default
~/.cache/synnax-agent), so parallel sessions share one API budget. On a rate limit, a
server error, or a network error, the script backs off and retries each query (15 s,
then 60 s). After a rate limit outlasts the retries, or a network error outlasts one
retry, later queries fail at once. A query
that still fails serves the stale cache, never ready. Every requested PR gets a row: an
error row when it cannot be read.
"""

import argparse
import json
import os
import re
import subprocess
import sys
import time
from collections.abc import Callable, Iterable
from dataclasses import dataclass
from pathlib import Path
from typing import Any

OWNER = "synnaxlabs"
REPO = "synnax"
URL = f"https://github.com/{OWNER}/{REPO}/pull/"
MAX_AGE = 60.0
BATCH = 10
PAGE = 100
BACKOFF = (15.0, 60.0)
MERGEABLE_WAIT = 3.0
WIDTH = 100
# Bump when the summary shape changes, so a cache entry of the old shape is refetched.
VERSION = 1

SEDOSAUR = "Sedosaur Review"
GATE = "Review gate"
CI_OK = "OK"
TIERS = ("review/bot", "review/human")
UI_PATHS = ("console/src/", "pluto/src/", "lyra/src/")
# Specs, benchmarks, and test helpers under UI_PATHS change no UI a user sees.
NOT_UI = (".spec.", ".bench.", "/testutil/", "/testutil.")
SCORE = re.compile(r"^Confidence Score: ([0-9])/5$")
# An image in the body, other than the badges of the review bots' blocks.
IMAGE = re.compile(r"!\[[^\]]*\]\(([^)\s]+)|<img\s[^>]*src=\"([^\"]+)", re.IGNORECASE)
BOT_BLOCK = re.compile(r"<!-- (\w+)_comment -->.*?<!-- /\1_comment -->", re.DOTALL)
TRANSIENT = re.compile(r"rate limit|HTTP 5[0-9][0-9]", re.IGNORECASE)
NETWORK = re.compile(
    r"connection reset|connection refused|i/o timeout|TLS handshake timeout"
    r"|no such host|network is unreachable|unexpected EOF",
    re.IGNORECASE,
)
RATE_LIMIT = re.compile(r"rate limit", re.IGNORECASE)

Query = Callable[[str], dict[str, Any]]


def cache_root() -> Path:
    """The folder the agent tools share: SYNNAX_AGENT_CACHE, else
    ~/.cache/synnax-agent."""
    env = os.environ.get("SYNNAX_AGENT_CACHE")
    return Path(env) if env else Path.home() / ".cache" / "synnax-agent"


class Transient(Exception):
    """GitHub refused the query for a rate limit, failed with a server error, or
    could not be reached for a network error, so a later retry can pass."""


class RateLimited(Transient):
    """GitHub refused the query for a rate limit, which holds for every later query
    until it resets."""


class Unreachable(Transient):
    """A network error kept the query from GitHub, such as a reset at a wake from
    sleep."""


def gh_query(query: str) -> dict[str, Any]:
    """Runs one GraphQL query through `gh` and returns its data."""
    proc = subprocess.run(
        ["gh", "api", "graphql", "-f", f"query={query}"],
        capture_output=True,
        text=True,
        timeout=120,
    )
    # stdout holds PR bodies and stderr can hold hints, so only a failed call's
    # stderr and GraphQL error types decide.
    if proc.returncode != 0 and RATE_LIMIT.search(proc.stderr):
        raise RateLimited(proc.stderr.strip())
    if proc.returncode != 0 and TRANSIENT.search(proc.stderr):
        raise Transient(proc.stderr.strip())
    if proc.returncode != 0 and NETWORK.search(proc.stderr):
        raise Unreachable(proc.stderr.strip())
    try:
        body: dict[str, Any] = json.loads(proc.stdout or "{}")
    except ValueError:
        body = {}
    # A number that names no pull request is a NOT_FOUND error next to the data.
    errors = [e for e in body.get("errors", []) if e.get("type") != "NOT_FOUND"]
    if any(e.get("type") == "RATE_LIMITED" for e in errors):
        raise RateLimited(f"GraphQL rate limit: {errors}")
    if (proc.returncode != 0 and not body.get("data")) or errors:
        raise RuntimeError(f"gh api graphql failed: {errors or proc.stderr.strip()}")
    data: dict[str, Any] = body["data"]
    return data


def with_backoff(
    query: Query,
    *,
    sleep: Callable[[float], None] = time.sleep,
    delays: Iterable[float] = BACKOFF,
) -> Query:
    """Wraps query so it waits and retries on a transient failure, once per delay.
    Once a call fails on a rate limit after every retry, or on a network error after
    one retry, each later call fails at once. So a board in a rate limit or an
    outage falls back to the cache without waiting per batch, while one retry still
    covers a short network failure. A server error fails only its own call."""
    delays = tuple(delays)
    failed: list[Transient] = []

    def run(q: str) -> dict[str, Any]:
        if failed:
            raise failed[0]
        unreachable = 0
        for delay in delays:
            try:
                return query(q)
            except Unreachable as e:
                unreachable += 1
                if unreachable > 1:
                    failed.append(e)
                    raise
                sleep(delay)
            except Transient:
                sleep(delay)
        try:
            return query(q)
        except (RateLimited, Unreachable) as e:
            failed.append(e)
            raise

    return run


def sel(field: str, inner: str) -> str:
    return f"{field}{{{inner}}}"


PAGE_INFO = "pageInfo{hasNextPage endCursor}"


@dataclass(frozen=True)
class Connection:
    """A connection of a pull request that is paged to its end. path leads from the
    pull request to the connection in the response."""

    name: str
    path: tuple[str | int, ...]
    wrap: Callable[[str], str]
    nodes: Callable[[int], str]

    def select(self, n: int, after: str | None) -> str:
        args = f"first:{PAGE}" + (f',after:"{after}"' if after else "")
        return self.wrap(
            sel(f"{self.name}({args})", PAGE_INFO + sel(" nodes", self.nodes(n)))
        )


def _contexts(n: int) -> str:
    run = (
        f"name status conclusion startedAt isRequired(pullRequestNumber:{n}) "
        "checkSuite{workflowRun{workflow{name}}}"
    )
    status = f"context state description isRequired(pullRequestNumber:{n})"
    return f"__typename ...on CheckRun{{{run}}} ...on StatusContext{{{status}}}"


CONNECTIONS = (
    Connection(
        "contexts",
        ("commits", "nodes", 0, "commit", "statusCheckRollup", "contexts"),
        lambda c: sel(
            "commits(last:1)", sel("nodes", sel("commit", sel("statusCheckRollup", c)))
        ),
        _contexts,
    ),
    Connection(
        "reviewThreads", ("reviewThreads",), lambda c: c, lambda _: "isResolved"
    ),
    Connection("files", ("files",), lambda c: c, lambda _: "path"),
    Connection("labels", ("labels",), lambda c: c, lambda _: "name"),
    Connection(
        "latestOpinionatedReviews",
        ("latestOpinionatedReviews",),
        lambda c: c,
        lambda _: "state author{login __typename} commit{oid}",
    ),
)

# The Sedosaur runs of the last commits, newest last; an older one is stale anyway.
# The Review gate reads at most 100 runs of the head, so 100 is enough here too.
REVIEWED = (
    "reviewed:commits(last:10){nodes{commit{oid "
    f'checkSuites(last:10,filterBy:{{checkName:"{SEDOSAUR}"}}){{nodes{{app{{slug}} '
    f'checkRuns(last:100,filterBy:{{checkName:"{SEDOSAUR}"}}){{nodes{{'
    "title conclusion status startedAt externalId}}}}}}}"
)

FIELDS = (
    "number url title state isDraft mergeable mergeStateStatus headRefName headRefOid "
    "baseRefName body mergedAt author{login} mergeQueueEntry{position state} "
    "autoMergeRequest{enabledAt} "
    "stack{number entries(first:100){nodes{position pullRequest{number state}}}} "
    "commits(last:1){nodes{commit{oid statusCheckRollup{state}}}} "
)


def pr_query(numbers: list[int]) -> str:
    parts = []
    for n in numbers:
        conns = " ".join(c.select(n, None) for c in CONNECTIONS if c.name != "contexts")
        head = CONNECTIONS[0].select(n, None)
        parts.append(
            f"p{n}:pullRequest(number:{n}){{{FIELDS}{conns} {head} {REVIEWED}}}"
        )
    return _repo(" ".join(parts))


def _repo(inner: str) -> str:
    return (
        f'{{repository(owner:"{OWNER}",name:"{REPO}"){{{inner}}} '
        "rateLimit{cost remaining resetAt}}"
    )


def _get(obj: Any, path: Iterable[str | int]) -> Any:
    for key in path:
        if obj is None:
            return None
        if isinstance(key, int):
            obj = obj[key] if len(obj) > key else None
        else:
            obj = obj.get(key)
    return obj


def fetch(
    numbers: list[int], query: Query, *, sleep: Callable[[float], None] = time.sleep
) -> dict[int, dict[str, Any]]:
    """Returns the raw pull requests, with every connection paged to its end. A
    number that names no pull request is left out. Raises RuntimeError when a
    connection is gone on a later page."""
    raw: dict[int, dict[str, Any]] = {}
    for i in range(0, len(numbers), BATCH):
        data = query(pr_query(numbers[i : i + BATCH]))
        for key, pr in data["repository"].items():
            if pr is not None:
                raw[int(key[1:])] = pr
    while pending := _pending(raw):
        for i in range(0, len(pending), BATCH):
            chunk = pending[i : i + BATCH]
            parts = [
                f"p{n}_{c.name}:pullRequest(number:{n}){{{c.select(n, after)}}}"
                for n, c, after in chunk
            ]
            data = query(_repo(" ".join(parts)))
            for n, c, _ in chunk:
                page = _get(data["repository"][f"p{n}_{c.name}"], c.path)
                if page is None:
                    # A push between the reads moved the head to a commit with no
                    # checks yet.
                    raise RuntimeError(f"#{n} lost its {c.name} while paging")
                conn = _get(raw[n], c.path)
                conn["nodes"].extend(page["nodes"])
                conn["pageInfo"] = page["pageInfo"]
    # GitHub computes mergeable on the first read, so read it again once.
    unknown = [
        n
        for n, pr in raw.items()
        if pr["state"] == "OPEN" and pr["mergeable"] == "UNKNOWN"
    ]
    if unknown:
        sleep(MERGEABLE_WAIT)
        parts = [f"m{n}:pullRequest(number:{n}){{mergeable}}" for n in unknown]
        data = query(_repo(" ".join(parts)))
        for n in unknown:
            raw[n]["mergeable"] = data["repository"][f"m{n}"]["mergeable"]
    return raw


def _pending(raw: dict[int, dict[str, Any]]) -> list[tuple[int, Connection, str]]:
    out = []
    for n, pr in raw.items():
        for c in CONNECTIONS:
            conn = _get(pr, c.path)
            if conn and conn["pageInfo"]["hasNextPage"]:
                out.append((n, c, conn["pageInfo"]["endCursor"]))
    return out


def search_mine(query: Query) -> list[int]:
    """Returns the numbers of every open PR the `gh` login wrote."""
    numbers: list[int] = []
    after = None
    while True:
        args = f"first:{PAGE}" + (f',after:"{after}"' if after else "")
        q = (
            f'{{search(query:"repo:{OWNER}/{REPO} is:pr is:open author:@me",'
            f"type:ISSUE,{args}){{{PAGE_INFO} nodes{{...on PullRequest{{number}}}}}}}}"
        )
        result = query(q)["search"]
        numbers += [node["number"] for node in result["nodes"] if node]
        if not result["pageInfo"]["hasNextPage"]:
            return sorted(numbers)
        after = result["pageInfo"]["endCursor"]


def _sedosaur(pr: dict[str, Any]) -> dict[str, Any]:
    """The newest Sedosaur run of this PR and base on the head, as the Review gate
    chooses it, else the newest one on an older commit."""
    key = f"{pr['number']}:{pr['baseRefName']}"
    head = pr["headRefOid"]
    newest: dict[str, dict[str, Any]] = {}
    for node in _get(pr, ("reviewed", "nodes")) or []:
        commit = node["commit"]
        for suite in _get(commit, ("checkSuites", "nodes")) or []:
            if _get(suite, ("app", "slug")) != "sedosaur":
                continue
            for run in _get(suite, ("checkRuns", "nodes")) or []:
                if run.get("externalId") != key:
                    continue
                old = newest.get(commit["oid"])
                if old is None or _started(run) >= _started(old["run"]):
                    newest[commit["oid"]] = {"run": run, "oid": commit["oid"]}
    best = newest.get(head)
    if best is None and newest:
        best = max(newest.values(), key=lambda b: _started(b["run"]))
    if best is None:
        return {"score": None, "on_head": False, "conclusion": None, "sha": None}
    run = best["run"]
    match = SCORE.match(run.get("title") or "")
    return {
        "score": int(match.group(1)) if match else None,
        "on_head": best["oid"] == head,
        "conclusion": (run.get("conclusion") or run.get("status") or "").lower(),
        "sha": best["oid"],
    }


def _started(run: dict[str, Any]) -> str:
    """When run started; a queued run has no start yet and is the newest."""
    started: str = run.get("startedAt") or "~"
    return started


def _latest(contexts: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Keeps the newest run of each check, since a rerun leaves the old run in the
    rollup."""
    latest: dict[tuple[str, str], dict[str, Any]] = {}
    for c in contexts:
        if c["__typename"] == "StatusContext":
            key = ("status", c["context"])
        else:
            workflow = _get(c, ("checkSuite", "workflowRun", "workflow", "name"))
            key = (workflow or "", c["name"])
        old = latest.get(key)
        if old is None or (c.get("startedAt") or "") >= (old.get("startedAt") or ""):
            latest[key] = c
    return list(latest.values())


def _checks(contexts: list[dict[str, Any]]) -> dict[str, Any]:
    failed, pending, required = [], 0, []
    ok = None
    gate = None
    contexts = _latest(contexts)
    for c in contexts:
        if c["__typename"] == "StatusContext":
            name, state = c["context"], c["state"].lower()
            if name == GATE:
                gate = {"state": state, "description": c.get("description") or ""}
        else:
            name = c["name"]
            done = c["status"] == "COMPLETED"
            state = (c.get("conclusion") or "").lower() if done else "pending"
            workflow = _get(c, ("checkSuite", "workflowRun", "workflow", "name"))
            if name == CI_OK and workflow == "CI":
                ok = state
        if c.get("isRequired"):
            required.append({"name": name, "state": state})
        if state in ("failure", "error", "cancelled", "timed_out", "action_required"):
            failed.append(name)
        elif state in ("pending", "expected", "queued", "in_progress"):
            pending += 1
    others = [r["state"] for r in required if r["name"] != GATE]
    if ok in _BAD or any(state in _BAD for state in others):
        ci = "fail"
    elif ok == "success" and all(state in _GREEN for state in others):
        ci = "pass"
    elif contexts:
        ci = "pending"
    else:
        ci = "none"
    return {
        "ci": ci,
        "ok": ok,
        "failed": sorted(set(failed) - {GATE}),
        "pending": pending,
        "total": len(contexts),
        "required": required,
        "gate": gate,
    }


_BAD = ("failure", "error", "cancelled", "timed_out", "action_required")
_GREEN = ("success", "skipped", "neutral")


def summarize(pr: dict[str, Any]) -> dict[str, Any]:
    """Derives the board fields and readiness of one raw pull request."""
    n = pr["number"]
    contexts = _get(pr, (*CONNECTIONS[0].path, "nodes")) or []
    checks = _checks(contexts)
    labels = [node["name"] for node in pr["labels"]["nodes"]]
    tiers = [name for name in labels if name in TIERS]
    reviews = pr["latestOpinionatedReviews"]["nodes"]
    humans = [
        r for r in reviews if _get(r, ("author", "__typename")) != "Bot" and r["author"]
    ]
    files = [node["path"] for node in pr["files"]["nodes"]]
    ui = any(f.startswith(UI_PATHS) and not any(m in f for m in NOT_UI) for f in files)
    screenshots = _screenshots(pr.get("body") or "")
    threads = sum(1 for t in pr["reviewThreads"]["nodes"] if not t["isResolved"])
    queue = pr.get("mergeQueueEntry")
    stack = pr.get("stack")
    sedosaur = _sedosaur(pr)
    state = pr["state"].lower()
    summary: dict[str, Any] = {
        "number": n,
        "url": pr["url"],
        "title": pr["title"],
        "author": _get(pr, ("author", "login")),
        "state": state,
        "draft": pr["isDraft"],
        "merged": state == "merged",
        "queued": queue is not None,
        "queue": (
            {"position": queue["position"], "state": queue["state"].lower()}
            if queue
            else None
        ),
        "auto_merge": pr.get("autoMergeRequest") is not None,
        "head": pr["headRefName"],
        "head_sha": pr["headRefOid"],
        "base": pr["baseRefName"],
        "stack": _stack(stack),
        "mergeable": pr["mergeable"].lower(),
        "conflicts": pr["mergeable"] == "CONFLICTING",
        "checks": checks,
        "sedosaur": sedosaur,
        "threads": threads,
        "tier": tiers[0] if len(tiers) == 1 else None,
        "labels": labels,
        # The rulesets keep an approval after a push, so only one of the head counts.
        "approvals": sorted(
            r["author"]["login"]
            for r in humans
            if r["state"] == "APPROVED"
            and _get(r, ("commit", "oid")) == pr["headRefOid"]
        ),
        "changes_requested": sorted(
            r["author"]["login"] for r in humans if r["state"] == "CHANGES_REQUESTED"
        ),
        "ui": ui,
        "screenshots": screenshots,
    }
    summary["blockers"] = blockers(summary)
    summary["ready"] = state == "open" and not summary["blockers"]
    return summary


def _screenshots(body: str) -> bool:
    body = BOT_BLOCK.sub("", body)
    for m in IMAGE.finditer(body):
        url = (m.group(1) or m.group(2)).split("?")[0]
        if not url.lower().endswith(".svg"):
            return True
    return False


def _stack(stack: dict[str, Any] | None) -> dict[str, Any] | None:
    if not stack:
        return None
    entries = sorted(stack["entries"]["nodes"], key=lambda e: e["position"])
    return {
        "number": stack["number"],
        "open": [
            e["pullRequest"]["number"]
            for e in entries
            if e["pullRequest"]["state"] == "OPEN"
        ],
    }


# The status of a check run that has not finished.
_RUNNING = ("queued", "in_progress", "pending", "waiting", "requested")


def blockers(s: dict[str, Any]) -> list[str]:
    """Names each readiness rule an open pull request fails, in the order to fix
    them."""
    if s["state"] != "open":
        return []
    out = []
    if s["draft"]:
        out.append("draft")
    if s["conflicts"]:
        out.append("conflicts")
    elif s["mergeable"] == "unknown" and not s["queued"]:
        out.append("mergeable unknown")
    ci = s["checks"]["ci"]
    if ci != "pass":
        out.append({"fail": "CI failing", "pending": "CI running"}.get(ci, "no CI run"))
    if s["tier"] is None:
        out.append("no tier label")
    sed = s["sedosaur"]
    if not sed["on_head"] or sed["conclusion"] in _RUNNING:
        out.append("Sedosaur pending")
    elif sed["score"] != 5 or sed["conclusion"] != "success":
        out.append(f"Sedosaur {sed['score'] if sed['score'] is not None else '?'}/5")
    if s["threads"]:
        out.append(f"{s['threads']} open threads")
    if s["changes_requested"]:
        out.append("changes requested")
    if s["ui"] and not s["screenshots"]:
        out.append("screenshots")
    return out


class Cache:
    """Summaries on disk, one file per pull request, shared by every session."""

    def __init__(
        self, root: Path | None = None, *, clock: Callable[[], float] = time.time
    ) -> None:
        self.dir = (root or cache_root()) / "pr"
        self.clock = clock

    def get(self, n: int, max_age: float) -> dict[str, Any] | None:
        try:
            entry: dict[str, Any] = json.loads((self.dir / f"{n}.json").read_text())
        except (OSError, ValueError):
            return None
        if entry.get("version") != VERSION:
            return None
        if self.clock() - entry["fetched_at"] > max_age:
            return None
        summary: dict[str, Any] = entry["summary"]
        return summary

    def put(self, summary: dict[str, Any]) -> None:
        self.dir.mkdir(parents=True, exist_ok=True)
        entry = {"version": VERSION, "fetched_at": self.clock(), "summary": summary}
        path = self.dir / f"{summary['number']}.json"
        tmp = path.with_suffix(f".{os.getpid()}.tmp")
        tmp.write_text(json.dumps(entry))
        tmp.replace(path)


def board(
    numbers: Iterable[int],
    *,
    query: Query,
    cache: Cache,
    max_age: float = MAX_AGE,
    sleep: Callable[[float], None] = time.sleep,
) -> list[dict[str, Any]]:
    """Returns one row per pull request, in number order, and never drops one. A
    row comes from the cache when it is newer than max_age seconds. When a batch
    fails, each of its pull requests gets its cached summary marked stale, or an
    error row: {"number", "url", "error"}. A summary that cannot be written to the
    cache is still returned, and the failure is printed to stderr."""
    wanted = sorted(set(numbers))
    out = {n: s for n in wanted if (s := cache.get(n, max_age)) is not None}
    missing = [n for n in wanted if n not in out]
    for i in range(0, len(missing), BATCH):
        chunk = missing[i : i + BATCH]
        try:
            raw = fetch(chunk, query, sleep=sleep)
        except (Transient, RuntimeError, subprocess.SubprocessError) as e:
            for n in chunk:
                if (s := cache.get(n, float("inf"))) is not None:
                    out[n] = {**s, "stale": True, "ready": False}
                else:
                    out[n] = error_row(n, f"could not read: {e}")
            continue
        for n in chunk:
            if n in raw:
                out[n] = summarize(raw[n])
                try:
                    cache.put(out[n])
                except OSError as e:
                    # The cache only saves API budget, so the read still counts.
                    print(f"could not cache #{n}: {e}", file=sys.stderr)
            else:
                out[n] = error_row(n, "no such pull request")
    return [out[n] for n in wanted]


def error_row(n: int, error: str) -> dict[str, Any]:
    """The row of a pull request the board could not read."""
    return {"number": n, "url": f"{URL}{n}", "error": " ".join(error.split())[:200]}


def _state(s: dict[str, Any]) -> str:
    if s["merged"]:
        return "merged"
    if s["state"] == "closed":
        return "closed"
    if s["queue"]:
        bad = ", unmergeable" if s["queue"]["state"] == "unmergeable" else ""
        return f"queued {s['queue']['position']}{bad}"
    if s["auto_merge"]:
        return "auto-merge"
    return "draft" if s["draft"] else "open"


def _review(s: dict[str, Any]) -> str:
    sed = s["sedosaur"]
    if sed["score"] is None:
        text = "no score"
    else:
        text = f"{sed['score']}/5" + ("" if sed["on_head"] else " old")
    if s["approvals"]:
        text += " +" + ",".join(s["approvals"])
    return text


def _ci(s: dict[str, Any]) -> str:
    c = s["checks"]
    if c["ci"] == "fail":
        return f"fail {len(c['failed'])}"
    return {"pass": "pass", "pending": "running"}.get(c["ci"], "none")


def _waits(s: dict[str, Any]) -> str:
    if s["state"] != "open":
        return ""
    if s["ready"]:
        if s["queued"]:
            return "the queue"
        return "human review" if _needs_review(s) else "merge"
    return ", ".join(s["blockers"])


def _needs_review(s: dict[str, Any]) -> bool:
    return (
        s["tier"] == "review/human"
        and not s["approvals"]
        and not s["auto_merge"]
        and not s["queued"]
    )


def render_text(summaries: list[dict[str, Any]], width: int = WIDTH) -> str:
    """A board of one line per pull request that fits width columns."""
    rows = [_cells(s, s["url"]) for s in summaries]
    head = ("PR", "State", "CI", "Sedosaur", "Thr", "Waits on")
    widths = [max(len(r[i]) for r in [head, *rows]) for i in range(5)]
    lines = []
    for r in [head, *rows]:
        cells = [r[i].ljust(widths[i]) for i in range(5)]
        line = " ".join(cells) + " " + r[5]
        lines.append(line if len(line) <= width else line[: width - 1] + "…")
    return "\n".join(lines) + "\n" + todo(summaries)


def _cells(s: dict[str, Any], link: str) -> tuple[str, ...]:
    if "error" in s:
        return (link, "error", "-", "-", "-", s["error"])
    waits = _waits(s)
    if s.get("stale"):
        waits = "stale: " + waits
    return (link, _state(s), _ci(s), _review(s), str(s["threads"]), waits)


def render_markdown(summaries: list[dict[str, Any]]) -> str:
    """A Markdown table with short link text, so it renders within 100 columns."""
    lines = [
        "| PR | State | CI | Sedosaur | Thr | Waits on |",
        "| --- | --- | --- | --- | --- | --- |",
    ]
    for s in summaries:
        cells = list(_cells(s, f"[#{s['number']}]({s['url']})"))
        cells[5] = cells[5] or "-"
        lines.append("| " + " | ".join(cells) + " |")
    return "\n".join(lines) + "\n\n" + todo(summaries)


def todo(summaries: list[dict[str, Any]]) -> str:
    """The actions the board asks for: reviews for the user, fixes for the agent."""
    errors = [s for s in summaries if "error" in s]
    read = [s for s in summaries if "error" not in s]
    user = [f"- Review #{s['number']}" for s in read if s["ready"] and _needs_review(s)]
    agent = [f"- #{s['number']}: {s['error']}" for s in errors]
    agent += [
        f"- #{s['number']}: could not read it again; the row is old"
        for s in read
        if s.get("stale")
    ]
    read = [s for s in read if not s.get("stale")]
    agent += [
        f"- #{s['number']}: {', '.join(s['blockers'])}"
        for s in read
        if s["blockers"] and not set(s["blockers"]) <= _WAITING
    ]
    out = ["For you:", *(user or ["- Nothing"]), "For the agent:"]
    out += agent or ["- Nothing"]
    return "\n".join(out) + "\n"


# Blockers that clear without work: the agent only waits.
_WAITING = {"CI running", "Sedosaur pending", "mergeable unknown"}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("numbers", nargs="*", type=int)
    parser.add_argument("--mine", action="store_true")
    parser.add_argument("--fleet", action="append", default=[])
    parser.add_argument(
        "--format", choices=("text", "markdown", "json"), default="text"
    )
    parser.add_argument("--max-age", type=float, default=MAX_AGE)
    args = parser.parse_args(argv)
    query = with_backoff(gh_query)
    numbers = list(args.numbers)
    if args.mine:
        try:
            numbers += search_mine(query)
        except (Transient, RuntimeError, subprocess.SubprocessError) as e:
            print(f"--mine: the search failed: {e}", file=sys.stderr)
    for name in args.fleet:
        path = cache_root() / "fleet" / f"{name}.json"
        try:
            numbers += json.loads(path.read_text())["prs"]
        except FileNotFoundError:
            parser.error(f"no fleet {name}: {path} does not exist")
    if not numbers:
        parser.error("give PR numbers, --mine, or a fleet with PRs")
    summaries = board(numbers, query=query, cache=Cache(), max_age=args.max_age)
    if args.format == "json":
        print(json.dumps(summaries, indent=2))
    elif args.format == "markdown":
        print(render_markdown(summaries), end="")
    else:
        print(render_text(summaries), end="")
    return 0


if __name__ == "__main__":
    sys.exit(main())
