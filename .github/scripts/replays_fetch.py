#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reads what the weekly recording triage agent needs from PostHog into a directory.

Usage: replays_fetch.py <dir>

The agent reads text that users typed, so it never holds the PostHog key. This script
runs before it with POSTHOG_PERSONAL_API_KEY, a read-only key, and writes:

- groups.json: the top Replay Vision groups of each scanner by people, with up to 5
  members each.
- errors.json: the top error tracking issues of external Desktop exceptions by people,
  with up to 5 events each.
- sessions/<session>.json: the Desktop version, operating system, and events of each
  session, and the text of its recording around each cited moment.

Keeps no field that names a person. Times are seconds from the start of the recording.
Prints counts only, because logs on a public repository are public.
"""

import http.client
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import zlib
from collections import Counter
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from pathlib import Path
from typing import Any

POSTHOG = "https://us.posthog.com"
PROJECT = 621680
API = f"{POSTHOG}/api/projects/{PROJECT}"
RECORDINGS = f"{POSTHOG}/api/environments/{PROJECT}/session_recordings"
EXTERNAL = (
    "properties.$host IN ('localhost', 'tauri.localhost') "
    "AND properties.environment = 'production' "
    "AND person_id NOT IN COHORT 584976"
)
# Clients set the session ID, and the bundle puts it in file names and URLs.
SESSION = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")
# Events that carry no evidence of a problem.
NOISE = (
    "('$autocapture', '$web_vitals', '$feature_flag_called', '$set', '$identify', "
    "'$groupidentify', '$dead_click', '$heatmap')"
)

TOP = 10
MEMBERS = 5
MOMENTS = 4
EVENTS = 300
BATCH = 20
# Blobs per snapshot request. A request for 20 can time out.
CHUNK = 10
BLOBS = 300
TRIES = 5
BUDGET_SECONDS = 30 * 60
AROUND_MS = 30_000
NEAR_MS = 10_000
CLUSTER_MS = 120_000
SCREEN = 8000
CHANGES = 150
CHANGE = 200
FRAMES = 30
FIELD_BYTES = 64 << 20

# rrweb event types, incremental sources, and node types.
FULL, INCREMENTAL, PLUGIN = 2, 3, 6
MUTATION, MOUSE, INPUT = 0, 2, 5
TEXT = 3
CLICKS = {2: "click", 3: "right click", 4: "double click"}
# The fields of a mutation or a style sheet rule that posthog-js compresses.
PACKED = {"adds", "removes", "texts", "attributes"}
HIDDEN = {"script", "style", "head", "noscript", "template"}
FIELDS = {"input", "textarea", "select"}
FRAME_KEYS = (
    "source",
    "filename",
    "resolved_name",
    "mangled_name",
    "function",
    "line",
    "lineno",
    "column",
    "colno",
    "in_app",
)

ISSUES_QUERY = f"""
SELECT properties.$exception_issue_id, count(DISTINCT person_id) AS people,
  count() AS events
FROM events
WHERE event = '$exception' AND timestamp > now() - INTERVAL 7 DAY AND {EXTERNAL}
  AND properties.$exception_issue_id IS NOT NULL
GROUP BY properties.$exception_issue_id
ORDER BY people DESC, events DESC
LIMIT {TOP}
"""

SAMPLES_QUERY = f"""
SELECT properties.$exception_issue_id, timestamp, $session_id,
  properties.$exception_list, properties.version, properties.$os
FROM events
WHERE event = '$exception' AND timestamp > now() - INTERVAL 7 DAY AND {EXTERNAL}
  AND has({{issues}}, properties.$exception_issue_id)
ORDER BY timestamp DESC
LIMIT {MEMBERS} BY properties.$exception_issue_id
LIMIT {TOP * MEMBERS}
"""

# Exits, restarts, and launches come first, so a storm of exceptions cannot cut them.
EVENTS_QUERY = f"""
SELECT $session_id, timestamp, event, properties.version, properties.install_id,
  properties.$os, properties.reason, properties.exit_code, properties.uptime_seconds,
  properties.$exception_issue_id, properties.$exception_list
FROM events
WHERE has({{sessions}}, $session_id) AND timestamp > now() - INTERVAL 8 DAY
  AND event NOT IN {NOISE}
ORDER BY event IN ('core_exited', 'core_restart_exhausted', 'app_opened') DESC,
  timestamp
LIMIT {EVENTS} BY $session_id
LIMIT {EVENTS * BATCH}
"""

# Older releases send the version only on app_opened.
OPENS_QUERY = """
SELECT properties.install_id, timestamp, properties.version
FROM events
WHERE event = 'app_opened' AND has({installs}, properties.install_id)
  AND timestamp > now() - INTERVAL 90 DAY
ORDER BY timestamp DESC
LIMIT 20 BY properties.install_id
LIMIT 4000
"""

# Sends a request: method, URL, JSON body or None, and headers. Returns the body.
Send = Callable[[str, str, dict[str, Any] | None, dict[str, str]], bytes]
# A window ID and an rrweb event.
Event = tuple[str, dict[str, Any]]


@dataclass(frozen=True)
class Scanner:
    id: str
    name: str
    # PostHog hides the groups it judges routine, but each crash is a problem.
    routine: bool


SCANNERS = (
    Scanner("01a239da-c6f1-7a9f-a17b-60204c879af7", "Desktop problems", False),
    Scanner(
        "01a239db-25c0-70c1-be0e-d1cbcc9a8d41", "Desktop before a Core crash", True
    ),
)


class Failed(Exception):
    """A request failed. The message names the endpoint and the status only."""

    def __init__(self, message: str, status: int | None = None) -> None:
        super().__init__(message)
        self.status = status


class Unreadable(Exception):
    """A recording does not decode. The message is a fixed reason."""


def send(
    method: str, url: str, body: dict[str, Any] | None, headers: dict[str, str]
) -> bytes:
    """Sends one HTTP request and returns the response body."""
    data = None if body is None else json.dumps(body).encode()
    if data is not None:
        headers = {**headers, "Content-Type": "application/json"}
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    with urllib.request.urlopen(req, timeout=120) as response:
        out: bytes = response.read()
    return out


@dataclass(frozen=True)
class Blob:
    key: str
    start: int
    end: int


class PostHog:
    """Reads the PostHog API. Retries a rate limit, a server error, and a dropped
    connection."""

    def __init__(
        self, send: Send, key: str, sleep: Callable[[float], None] = time.sleep
    ) -> None:
        self._send = send
        self._headers = {"Authorization": f"Bearer {key}"}
        self._sleep = sleep

    def _call(
        self, kind: str, method: str, url: str, body: dict[str, Any] | None = None
    ) -> bytes:
        for attempt in range(TRIES):
            try:
                return self._send(method, url, body, self._headers)
            except urllib.error.HTTPError as e:
                if e.code == 429:
                    after = e.headers.get("Retry-After", "") if e.headers else ""
                    wait = float(after) if after.isdigit() else 10.0
                elif e.code >= 500:
                    wait = 2.0**attempt
                else:
                    raise Failed(f"{kind} returned HTTP {e.code}", e.code) from None
            except (OSError, http.client.HTTPException):
                wait = 2.0**attempt
            self._sleep(min(wait, 60.0))
        raise Failed(f"{kind} failed {TRIES} times")

    def get(self, kind: str, path: str, **params: str | int) -> Any:
        url = f"{API}{path}?{urllib.parse.urlencode(params)}"
        return json.loads(self._call(kind, "GET", url))

    def query(self, kind: str, hogql: str, **values: Any) -> list[list[Any]]:
        body = {"query": {"kind": "HogQLQuery", "query": hogql, "values": values}}
        found = json.loads(self._call(kind, "POST", f"{API}/query/", body))
        rows: list[list[Any]] = found["results"]
        return rows

    def sources(self, session: str) -> list[Blob]:
        """Returns the blobs of a recording in order."""
        url = f"{RECORDINGS}/{session}/snapshots?blob_v2=true"
        found = json.loads(self._call("recording sources", "GET", url))["sources"]
        blobs = [
            Blob(s["blob_key"], ms(s["start_timestamp"]), ms(s["end_timestamp"]))
            for s in found
            if s.get("source") == "blob_v2"
        ]
        return sorted(blobs, key=lambda b: int(b.key))

    def blobs(self, session: str, first: str, last: str) -> str:
        """Returns the JSON lines of the blobs from first to last."""
        query = {"source": "blob_v2", "start_blob_key": first, "end_blob_key": last}
        url = f"{RECORDINGS}/{session}/snapshots?{urllib.parse.urlencode(query)}"
        return self._call("recording blobs", "GET", url).decode()


@dataclass
class Session:
    id: str
    # The moments to read, best first: the scanners' key moments and cited moments in
    # seconds from the start of the recording, and the errors in epoch milliseconds.
    key_moments: list[int] = field(default_factory=list)
    errors_at: list[int] = field(default_factory=list)
    cited: list[int] = field(default_factory=list)
    version: str | None = None
    os: str | None = None
    install: str | None = None
    first: int | None = None
    start: int | None = None
    events: list[dict[str, Any]] = field(default_factory=list)
    events_cut: bool = False
    recording: str = "not read: out of time"
    moments: list[dict[str, Any]] = field(default_factory=list)


def ms(value: str) -> int:
    """Returns the epoch milliseconds of an ISO 8601 time."""
    at = datetime.fromisoformat(value)
    if at.tzinfo is None:
        at = at.replace(tzinfo=UTC)
    return int(at.timestamp() * 1000)


def session_id(value: Any) -> str | None:
    """Returns the value when it is a session ID, and None otherwise."""
    return value if isinstance(value, str) and SESSION.fullmatch(value) else None


def unpack(text: str) -> Any:
    """Decodes a field that posthog-js stored as gzip bytes in a latin1 string."""
    try:
        raw = text.encode("latin-1")
    except UnicodeEncodeError:
        raise Unreadable("a field is not latin1 bytes") from None
    if raw[:2] != b"\x1f\x8b":
        raise Unreadable("a field is not gzip")
    inflate = zlib.decompressobj(wbits=31)
    try:
        out = inflate.decompress(raw, FIELD_BYTES)
    except zlib.error:
        raise Unreadable("a field does not inflate") from None
    if inflate.unconsumed_tail:
        raise Unreadable("a field is too large")
    return json.loads(out)


def decompress(event: dict[str, Any]) -> dict[str, Any]:
    """Returns the event with each compressed field decoded."""
    data = event.get("data")
    if event.get("type") == FULL and isinstance(data, str):
        return {**event, "data": unpack(data)}
    if event.get("type") == INCREMENTAL and isinstance(data, dict):
        packed = {
            k: unpack(v) for k, v in data.items() if k in PACKED and type(v) is str
        }
        if packed:
            return {**event, "data": {**data, **packed}}
    return event


def parse_lines(text: str) -> list[Event]:
    """Returns the events of a snapshot response, in any of its line shapes."""
    events: list[Event] = []
    # Not splitlines: a gzip field holds bytes such as \x85 that it also breaks at.
    for line in text.split("\n"):
        if not line.strip():
            continue
        item = json.loads(line)
        if isinstance(item, list):
            events.append((str(item[0]), decompress(item[1])))
        elif isinstance(item.get("data"), list):
            window = str(item.get("window_id") or item.get("windowId"))
            events += [(window, decompress(e)) for e in item["data"]]
        else:
            events.append((str(item.get("windowId")), decompress(item)))
    return events


@dataclass
class Node:
    kind: int
    tag: str
    text: str
    attributes: dict[str, str]
    parent: int | None
    value: str | None = None
    children: list[int] = field(default_factory=list)


class Mirror:
    """The DOM of one window, rebuilt from rrweb events."""

    def __init__(self, node: dict[str, Any]) -> None:
        self.nodes: dict[int, Node] = {}
        self.root: int = node["id"]
        self._insert(node, None, None)

    def _insert(
        self, serialized: dict[str, Any], parent: int | None, before: int | None
    ) -> None:
        stack = [(serialized, parent, before)]
        while stack:
            s, parent, before = stack.pop()
            self.remove(s["id"])
            attributes = s.get("attributes") or {}
            self.nodes[s["id"]] = Node(
                kind=s["type"],
                tag=str(s.get("tagName", "")).lower(),
                text=s.get("textContent") or "",
                attributes={k: v for k, v in attributes.items() if isinstance(v, str)},
                parent=parent,
            )
            if parent is not None and parent in self.nodes:
                siblings = self.nodes[parent].children
                at = siblings.index(before) if before in siblings else len(siblings)
                siblings.insert(at, s["id"])
            children = s.get("childNodes") or []
            stack += [(c, s["id"], None) for c in reversed(children)]

    def remove(self, id_: int) -> None:
        node = self.nodes.get(id_)
        if node is None:
            return
        if node.parent in self.nodes and id_ in self.nodes[node.parent].children:
            self.nodes[node.parent].children.remove(id_)
        stack = [id_]
        while stack:
            gone = self.nodes.pop(stack.pop(), None)
            if gone is not None:
                stack += gone.children

    def _shown(self, id_: int | None) -> bool:
        while id_ is not None and id_ in self.nodes:
            if self.nodes[id_].tag in HIDDEN:
                return False
            id_ = self.nodes[id_].parent
        return True

    def lines(self, id_: int) -> list[str]:
        """Returns the text and the field values under a node, in document order."""
        if not self._shown(id_):
            return []
        out: list[str] = []
        stack = [id_]
        while stack:
            node = self.nodes.get(stack.pop())
            if node is None or node.tag in HIDDEN:
                continue
            if node.kind == TEXT and (text := " ".join(node.text.split())):
                out.append(text)
            elif node.tag in FIELDS:
                value = (
                    node.attributes.get("value") if node.value is None else node.value
                )
                if value:
                    out.append(f"[{node.tag}: {value}]")
            stack += reversed(node.children)
        return out

    def text(self, id_: int) -> str:
        return " ".join(self.lines(id_))

    def screen(self) -> str:
        lines = self.lines(self.root)
        kept = [line for i, line in enumerate(lines) if i == 0 or lines[i - 1] != line]
        return "\n".join(kept)[:SCREEN]

    def mutate(self, data: dict[str, Any]) -> list[tuple[str, str]]:
        """Applies a mutation. Returns the text it removed, added, and changed."""
        changes: list[tuple[str, str]] = []
        for r in data.get("removes") or []:
            if text := self.text(r["id"]):
                changes.append(("removed", text))
            self.remove(r["id"])
        # An add waits for its parent and its next sibling, as the rrweb player does.
        added: list[int] = []
        pending: list[dict[str, Any]] = list(data.get("adds") or [])
        while pending:
            waiting = []
            for a in pending:
                after = a.get("nextId")
                if a["parentId"] in self.nodes and (
                    after is None or after in self.nodes
                ):
                    self._insert(a["node"], a["parentId"], after)
                    added.append(a["node"]["id"])
                else:
                    waiting.append(a)
            if len(waiting) == len(pending):
                break
            pending = waiting
        for a in pending:
            if a["parentId"] in self.nodes:
                self._insert(a["node"], a["parentId"], None)
                added.append(a["node"]["id"])
        new = set(added)
        for id_ in added:
            node = self.nodes.get(id_)
            if node is not None and node.parent not in new and (text := self.text(id_)):
                changes.append(("added", text))
        for t in data.get("texts") or []:
            node = self.nodes.get(t["id"])
            if node is not None:
                node.text = t.get("value") or ""
                if (text := " ".join(node.text.split())) and self._shown(t["id"]):
                    changes.append(("text", text))
        for a in data.get("attributes") or []:
            node = self.nodes.get(a["id"])
            for name, value in (a.get("attributes") or {}).items():
                if node is not None and value is None:
                    node.attributes.pop(name, None)
                elif node is not None and isinstance(value, str):
                    node.attributes[name] = value
        return changes

    def input(self, data: dict[str, Any]) -> list[tuple[str, str]]:
        node = self.nodes.get(data.get("id", -1))
        text = data.get("text")
        if node is None or not isinstance(text, str):
            return []
        node.value = text
        return [("input", text)] if text else []

    def click(self, data: dict[str, Any]) -> list[tuple[str, str]]:
        node = self.nodes.get(data.get("id", -1))
        if node is None:
            return []
        return [(CLICKS[data["type"]], self.text(data["id"]) or f"<{node.tag}>")]


def apply(
    mirrors: dict[str, Mirror], window: str, event: dict[str, Any]
) -> list[tuple[str, str]]:
    """Applies an event to its window. Returns what it changed on screen."""
    kind, data = event.get("type"), event.get("data") or {}
    if kind == FULL:
        mirrors[window] = Mirror(data["node"])
        return []
    if kind == PLUGIN and data.get("plugin") == "rrweb/console@1":
        payload = data.get("payload") or {}
        level = payload.get("level")
        if level in ("error", "warn"):
            text = " ".join(str(p) for p in payload.get("payload") or [])
            return [(f"console {level}", text)]
        return []
    mirror = mirrors.get(window)
    if kind != INCREMENTAL or mirror is None:
        return []
    source = data.get("source")
    if source == MUTATION:
        return mirror.mutate(data)
    if source == INPUT:
        return mirror.input(data)
    if source == MOUSE and data.get("type") in CLICKS:
        return mirror.click(data)
    return []


def ready(events: list[Event], t0: int, t1: int) -> bool:
    """Whether each window with an event from t0 to t1 has a full snapshot before its
    first one, so the replay can rebuild its DOM."""
    first: dict[str, int] = {}
    full: dict[str, int] = {}
    for window, e in events:
        ts: int = e["timestamp"]
        if t0 <= ts <= t1:
            first[window] = min(ts, first.get(window, ts))
        if e.get("type") == FULL:
            full[window] = min(ts, full.get(window, ts))
    return all(window in full and full[window] <= ts for window, ts in first.items())


def replay(
    events: list[Event], start: int, moments: list[int], labels: dict[str, str]
) -> list[dict[str, Any]]:
    """Returns the screen of each window at each moment, and the changes from 30
    seconds before each moment to 30 seconds after it."""
    mirrors: dict[str, Mirror] = {}
    last: dict[str, int] = {}
    reads: list[dict[str, Any]] = [
        {"second": (m - start) // 1000, "windows": [], "changes": []} for m in moments
    ]

    def capture(read: dict[str, Any]) -> None:
        for window, mirror in mirrors.items():
            second = round((last[window] - start) / 1000, 1)
            screen = {"window": labels[window], "last_event": second}
            read["windows"].append({**screen, "text": mirror.screen()})

    i = 0
    for window, event in events:
        ts = event["timestamp"]
        if ts > moments[-1] + AROUND_MS:
            break
        while i < len(moments) and ts > moments[i]:
            capture(reads[i])
            i += 1
        label = labels.setdefault(window, f"window {len(labels) + 1}")
        last[window] = ts
        changes = apply(mirrors, window, event)
        second = round((ts - start) / 1000, 1)
        for read, moment in zip(reads, moments, strict=True):
            if abs(ts - moment) > AROUND_MS:
                continue
            for kind, text in changes:
                if len(read["changes"]) < CHANGES:
                    entry = {"second": second, "window": label, "kind": kind}
                    read["changes"].append({**entry, "text": text[:CHANGE]})
    for read in reads[i:]:
        capture(read)
    return reads


def clusters(moments: list[int]) -> list[list[int]]:
    """Splits sorted moments into runs that one replay reads."""
    out: list[list[int]] = []
    for m in moments:
        if out and m - out[-1][-1] <= CLUSTER_MS:
            out[-1].append(m)
        else:
            out.append([m])
    return out


class Reader:
    """Reads the recordings of the sessions until the time budget runs out."""

    def __init__(
        self, posthog: PostHog, deadline: float, clock: Callable[[], float]
    ) -> None:
        self._posthog = posthog
        self._deadline = deadline
        self._clock = clock

    def read(self, s: Session) -> None:
        if self._clock() > self._deadline:
            raise Unreadable("out of time")
        blobs = self._posthog.sources(s.id)
        if not blobs:
            s.recording = "not read: no recording"
            return
        s.start = min(b.start for b in blobs)
        candidates = [s.start + 1000 * k for k in s.key_moments] + s.errors_at
        candidates += [s.start + 1000 * c for c in s.cited]
        moments: list[int] = []
        for m in candidates:
            if len(moments) < MOMENTS and all(abs(m - k) > NEAR_MS for k in moments):
                moments.append(m)
        cache: dict[int, list[Event]] = {}
        labels: dict[str, str] = {}
        for run in clusters(sorted(moments)):
            t0, t1 = run[0] - AROUND_MS, run[-1] + AROUND_MS
            if events := self._load(s.id, blobs, t0, t1, cache):
                s.moments += replay(events, s.start, run, labels)
        s.recording = "read"

    def _load(
        self,
        session: str,
        blobs: list[Blob],
        t0: int,
        t1: int,
        cache: dict[int, list[Event]],
    ) -> list[Event]:
        """Returns the events from the last full snapshot of each window before t0 to
        t1, in time order."""
        need = [i for i, b in enumerate(blobs) if b.end >= t0 and b.start <= t1]
        if not need:
            return []
        lo, hi = need[0] // CHUNK, need[-1] // CHUNK

        def chunk(c: int) -> list[Event]:
            if c not in cache:
                if self._clock() > self._deadline:
                    raise Unreadable("out of time")
                last = min(len(blobs), (c + 1) * CHUNK) - 1
                text = self._posthog.blobs(
                    session, blobs[c * CHUNK].key, blobs[last].key
                )
                cache[c] = parse_lines(text)
            return cache[c]

        events = [e for c in range(lo, hi + 1) for e in chunk(c)]
        while lo > 0 and len(cache) < BLOBS // CHUNK and not ready(events, t0, t1):
            lo -= 1
            events = chunk(lo) + events
        return sorted(events, key=lambda e: int(e[1]["timestamp"]))


def exceptions(value: str | None) -> list[dict[str, Any]]:
    """Returns the type, value, and last frames of each exception in a list, or no
    exceptions when a client sent a list that does not decode."""
    out: list[dict[str, Any]] = []
    try:
        for e in json.loads(value) if value else []:
            frames = ((e.get("stacktrace") or {}).get("frames") or [])[-FRAMES:]
            kept = [
                {k: f[k] for k in FRAME_KEYS if f.get(k) is not None} for f in frames
            ]
            out.append({"type": e.get("type"), "value": e.get("value"), "frames": kept})
    except (ValueError, TypeError, AttributeError):
        return []
    return out


def member(observation: dict[str, Any]) -> dict[str, Any]:
    """Returns the fields of an observation that name no person."""
    out = observation["scanner_result"]["model_output"]
    segments = out.get("reasoning_segments") or out.get("summary_segments") or []
    key = out.get("key_moment_ms")
    entry = {
        "observation": observation["id"],
        "session": observation["session_id"],
        "tags": [*(out.get("tags") or []), *(out.get("tags_freeform") or [])],
        "confidence": out.get("confidence"),
        "title": out.get("title"),
        "text": out.get("reasoning") or out.get("summary"),
        "key_moment": None if key is None else key // 1000,
        "moments": sorted(
            {s["timestamp_ms"] // 1000 for s in segments if s.get("kind") == "chip"}
        ),
    }
    return {k: v for k, v in entry.items() if v not in (None, [], "")}


def read_groups(posthog: PostHog, scanner: Scanner) -> list[dict[str, Any]]:
    """Returns the scanner's top groups of the last 7 days with their members."""
    routine: dict[str, str] = {"include_routine": "true"} if scanner.routine else {}
    found = posthog.get(
        "groups",
        "/vision/groups/",
        scanner_id=scanner.id,
        date_from="-7d",
        order="people",
        limit=TOP,
        **routine,
    )
    groups = []
    for g in found["results"][:TOP]:
        members = posthog.get(
            "observations",
            f"/vision/scanners/{scanner.id}/observations/",
            group=g["id"],
            date_from="-7d",
            status="succeeded",
            limit=MEMBERS,
            **routine,
        )["results"][:MEMBERS]
        groups.append(
            {
                "id": g["id"],
                "name": g.get("name"),
                "status": g.get("status"),
                "people": g.get("people_count"),
                "observations": g.get("observation_count"),
                "observations_before": g.get("previous_observation_count"),
                "first_seen": g.get("first_seen"),
                "last_seen": g.get("last_seen"),
                "example_summary": g.get("example_summary"),
                "members": [member(o) for o in members if session_id(o["session_id"])],
            }
        )
    return groups


def read_errors(posthog: PostHog) -> list[dict[str, Any]]:
    """Returns the top error tracking issues of the last 7 days with their events."""
    top = posthog.query("error issues", ISSUES_QUERY)
    issues = {i: {"id": i, "people": p, "events": n, "samples": []} for i, p, n in top}
    if issues:
        rows = posthog.query("error events", SAMPLES_QUERY, issues=list(issues))
        for issue, at, session, found, version, os_ in rows:
            sample = {
                "at": ms(at),
                "session": session_id(session),
                "version": version,
                "os": os_,
                "exceptions": exceptions(found),
            }
            issues[issue]["samples"].append(sample)
    return list(issues.values())


def read_events(posthog: PostHog, sessions: dict[str, Session]) -> None:
    """Reads each session's events, Desktop version, and operating system."""
    ids = list(sessions)
    for i in range(0, len(ids), BATCH):
        rows = posthog.query(
            "session events", EVENTS_QUERY, sessions=ids[i : i + BATCH]
        )
        for sid, at, event, version, install, os_, *rest in rows:
            s = sessions[sid]
            s.first = ms(at) if s.first is None else min(s.first, ms(at))
            s.version = s.version or version or None
            s.install = s.install or install or None
            s.os = s.os or os_ or None
            reason, code, uptime, issue, found = rest
            entry = {
                "at": ms(at),
                "event": event,
                "reason": reason,
                "exit_code": code,
                "uptime_seconds": uptime,
                "error_issue": issue,
                "exceptions": exceptions(found) if found else None,
            }
            s.events.append({k: v for k, v in entry.items() if v is not None})
    for s in sessions.values():
        s.events.sort(key=lambda e: e["at"])
        s.events_cut = len(s.events) >= EVENTS
    lacking = {s.install for s in sessions.values() if s.install and not s.version}
    if not lacking:
        return
    opens: dict[str, list[tuple[int, str]]] = {}
    for install, at, version in posthog.query(
        "app opens", OPENS_QUERY, installs=sorted(lacking)
    ):
        if version:
            opens.setdefault(install, []).append((ms(at), version))
    for s in sessions.values():
        if s.version or s.install is None or s.first is None:
            continue
        before = [o for o in opens.get(s.install, []) if o[0] <= s.first]
        s.version = max(before)[1] if before else None


def session_file(s: Session) -> dict[str, Any]:
    """Returns the session's bundle file. Without a recording, times count from the
    first event."""
    base = s.start if s.start is not None else s.first or 0
    events = [
        {"second": round((e["at"] - base) / 1000, 1)}
        | {k: v for k, v in e.items() if k != "at"}
        for e in s.events
    ]
    return {
        "session": s.id,
        "version": s.version,
        "os": s.os,
        "recording": s.recording,
        "events": events,
        "events_cut": s.events_cut,
        "moments": s.moments,
    }


def fetch(
    posthog: PostHog, out: Path, deadline: float, clock: Callable[[], float]
) -> Counter[str]:
    """Writes the bundle to out and returns its counts."""
    counts: Counter[str] = Counter()
    scanners = []
    # Each source lists its sessions, best first.
    sources: list[list[str]] = []
    sessions: dict[str, Session] = {}
    for scanner in SCANNERS:
        groups = read_groups(posthog, scanner)
        scanners.append({"id": scanner.id, "name": scanner.name, "groups": groups})
        for g in groups:
            counts["groups"] += 1
            sources.append([m["session"] for m in g["members"]])
            for m in g["members"]:
                counts["members"] += 1
                s = sessions.setdefault(m["session"], Session(m["session"]))
                if "key_moment" in m:
                    s.key_moments.append(m["key_moment"])
                s.cited += m.get("moments", [])
    errors = read_errors(posthog)
    for issue in errors:
        counts["error issues"] += 1
        sources.append([e["session"] for e in issue["samples"] if e["session"]])
        for e in issue["samples"]:
            counts["error events"] += 1
            if e["session"]:
                s = sessions.setdefault(e["session"], Session(e["session"]))
                s.errors_at.append(e["at"])
    read_events(posthog, sessions)
    order = [
        sid
        for rank in range(MEMBERS)
        for found in sources
        for sid in found[rank : rank + 1]
    ]
    reader = Reader(posthog, deadline, clock)
    for sid in dict.fromkeys(order):
        s = sessions[sid]
        try:
            reader.read(s)
        except Unreadable as e:
            s.recording = f"not read: {e}"
        except Failed as e:
            if e.status not in (None, 404):
                raise
            s.recording = "not read: the download failed"
        except (ValueError, KeyError, TypeError, IndexError, AttributeError):
            s.recording = "not read: an event does not decode"
        counts[f"recordings {s.recording}"] += 1
    for issue in errors:
        for sample in issue["samples"]:
            owner = sessions.get(sample["session"] or "")
            if owner is not None and owner.start is not None:
                sample["second"] = (sample["at"] - owner.start) // 1000
            del sample["at"]
    (out / "sessions").mkdir(parents=True, exist_ok=True)
    (out / "groups.json").write_text(json.dumps({"scanners": scanners}, indent=1))
    (out / "errors.json").write_text(json.dumps({"issues": errors}, indent=1))
    for s in sessions.values():
        path = out / "sessions" / f"{s.id}.json"
        path.write_text(json.dumps(session_file(s), indent=1))
    counts["sessions"] = len(sessions)
    return counts


def main(
    argv: list[str],
    send: Send = send,
    sleep: Callable[[float], None] = time.sleep,
    clock: Callable[[], float] = time.monotonic,
) -> int:
    if len(argv) != 1:
        print("Usage: replays_fetch.py <dir>", file=sys.stderr)
        return 2
    key = os.environ.get("POSTHOG_PERSONAL_API_KEY", "")
    if not key:
        print("POSTHOG_PERSONAL_API_KEY is empty.", file=sys.stderr)
        return 1
    posthog = PostHog(send, key, sleep)
    try:
        counts = fetch(posthog, Path(argv[0]), clock() + BUDGET_SECONDS, clock)
    except Failed as e:
        print(f"PostHog failed: {e}", file=sys.stderr)
        return 1
    # A traceback can quote recording data, and the log is public.
    except Exception as e:
        print(f"Failed with {type(e).__name__}.", file=sys.stderr)
        return 1
    for name, count in sorted(counts.items()):
        print(f"{name}: {count}")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
