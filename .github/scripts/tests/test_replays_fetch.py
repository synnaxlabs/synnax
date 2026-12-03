#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import gzip
import json
import urllib.error
import urllib.parse
from datetime import UTC, datetime
from email.message import Message
from pathlib import Path
from typing import Any

import pytest
import yaml

from replays_fetch import SCANNERS, Unreadable, main, ms, parse_lines, replay

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
KEY = "phx_test"
PROBLEMS, CRASHES = SCANNERS[0].id, SCANNERS[1].id
GROUP = "0190a000-0000-7000-8000-000000000001"
ERROR = "0190a000-0000-7000-8000-000000000002"
SESSION = "0190a000-0000-7000-8000-000000000003"
OBSERVATION = "0190a000-0000-7000-8000-000000000004"
START = ms("2026-12-01T00:00:01Z")
SCREEN = "Stop task\n[input: 42]\nFailed to start task\nfirst\nsecond"
# Text that only a person's fields hold, which no bundle file may keep.
PRIVATE = ("person@example.com", "Pat", "distinct-1", "install-1", "the prompt")


def pack(value: Any) -> str:
    """Compresses a field as posthog-js does: gzip bytes in a latin1 string."""
    return gzip.compress(json.dumps(value).encode()).decode("latin-1")


def text(id_: int, content: str) -> dict[str, Any]:
    return {"type": 3, "id": id_, "textContent": content}


def element(
    id_: int, tag: str, *children: dict[str, Any], **attributes: str
) -> dict[str, Any]:
    return {
        "type": 2,
        "id": id_,
        "tagName": tag,
        "attributes": attributes,
        "childNodes": list(children),
    }


DOCUMENT = {
    "type": 0,
    "id": 1,
    "childNodes": [
        element(
            3,
            "html",
            element(4, "head", element(5, "style", text(6, "body {}"))),
            element(
                7,
                "body",
                element(8, "button", text(9, "Start task")),
                element(10, "input", value=""),
            ),
        )
    ],
}


def event(at: int, kind: int, data: dict[str, Any] | str) -> dict[str, Any]:
    return {"type": kind, "timestamp": START + at, "data": data, "cv": "2024-10"}


def mutation(**fields: Any) -> dict[str, Any]:
    return {"source": 0, **{k: pack(v) for k, v in fields.items()}}


# One window that shows a task failing, and a second window with no full snapshot.
RECORDING = [
    ["w1", event(0, 4, {"href": "tauri://localhost/", "width": 800, "height": 600})],
    ["w1", event(0, 2, pack({"node": DOCUMENT, "initialOffset": {}}))],
    [
        "w1",
        event(
            4000,
            3,
            mutation(
                adds=[
                    {
                        "parentId": 7,
                        "nextId": None,
                        "node": element(11, "div", text(12, "Failed to start task")),
                    },
                    # Its next sibling comes later in the list.
                    {
                        "parentId": 7,
                        "nextId": 13,
                        "node": element(14, "p", text(15, "first")),
                    },
                    {
                        "parentId": 7,
                        "nextId": None,
                        "node": element(13, "p", text(16, "second")),
                    },
                ],
                removes=[],
                texts=[{"id": 9, "value": "Stop task"}],
                attributes=[{"id": 8, "attributes": {"disabled": ""}}],
            ),
        ),
    ],
    ["w1", event(5000, 3, {"source": 5, "id": 10, "text": "42", "isChecked": False})],
    ["w1", event(6000, 3, {"source": 2, "type": 2, "id": 8, "x": 1, "y": 1})],
    [
        "w2",
        event(6500, 3, mutation(adds=[], removes=[], texts=[], attributes=[])),
    ],
    [
        "w1",
        event(
            7000,
            6,
            {
                "plugin": "rrweb/console@1",
                "payload": {"level": "error", "payload": ['"boom"'], "trace": []},
            },
        ),
    ],
    [
        "w1",
        event(
            8000,
            3,
            mutation(adds=[], removes=[{"parentId": 7, "id": 11}], texts=[]),
        ),
    ],
]
JSONL = "\n".join(json.dumps(line) for line in RECORDING) + "\n"


def iso(at: int) -> str:
    return datetime.fromtimestamp((START + at) / 1000, UTC).isoformat()


class FakePostHog:
    """Answers the requests of one fetch and records them."""

    def __init__(self) -> None:
        self.sent: list[tuple[str, str, dict[str, Any] | None, dict[str, str]]] = []
        self.recording = JSONL
        self.groups = b""
        # The HTTP statuses that the first requests to a path fragment fail with.
        self.fail: dict[str, list[int]] = {}

    def __call__(
        self,
        method: str,
        url: str,
        body: dict[str, Any] | None,
        headers: dict[str, str],
    ) -> bytes:
        self.sent.append((method, url, body, headers))
        split = urllib.parse.urlsplit(url)
        for fragment, codes in self.fail.items():
            if fragment in split.path and codes:
                retry = Message()
                retry["Retry-After"] = "7"
                raise urllib.error.HTTPError(url, codes.pop(0), "no", retry, None)
        params = dict(urllib.parse.parse_qsl(split.query))
        if split.path.endswith("/vision/groups/"):
            return self.groups or json.dumps({"results": [self.group()]}).encode()
        if split.path.endswith("/observations/"):
            return json.dumps({"count": 1, "results": [self.observation()]}).encode()
        if split.path.endswith("/query/"):
            assert body is not None
            return json.dumps({"results": self.rows(body["query"]["query"])}).encode()
        assert split.path.endswith(f"/session_recordings/{SESSION}/snapshots")
        if params.get("blob_v2") == "true":
            blob = {"source": "blob_v2", "blob_key": "0"}
            ends = {"start_timestamp": iso(0), "end_timestamp": iso(8000)}
            return json.dumps({"sources": [{**blob, **ends}]}).encode()
        return self.recording.encode()

    def group(self) -> dict[str, Any]:
        return {
            "id": GROUP,
            "name": "Task fails to start",
            "status": "active",
            "people_count": 2,
            "observation_count": 3,
            "previous_observation_count": 1,
            "example_summary": "The task fails to start.",
        }

    def observation(self) -> dict[str, Any]:
        output = {
            "tags": ["error-shown"],
            "confidence": 0.9,
            "key_moment_ms": 6600,
            "reasoning": "The task fails to start.",
            "reasoning_segments": [
                {"kind": "text", "value": "The task fails"},
                {"kind": "chip", "timestamp_ms": 6600},
            ],
        }
        return {
            "id": OBSERVATION,
            "session_id": SESSION,
            "scanner_result": {"model_output": output},
            "scanner_snapshot": {"scanner_config": {"prompt": "the prompt"}},
            "recording_subject_email": "person@example.com",
            "distinct_id": "distinct-1",
            "triggered_by_user": {"first_name": "Pat", "email": "person@example.com"},
        }

    def rows(self, query: str) -> list[list[Any]]:
        if "count(DISTINCT person_id)" in query:
            return [[ERROR, 3, 9]]
        if "event = '$exception'" in query:
            frames = [{"source": "assets/index.js", "line": 7, "raw_id": "x"}]
            found = [
                {"type": "Error", "value": "boom", "stacktrace": {"frames": frames}}
            ]
            sample = [ERROR, iso(4500), SESSION, json.dumps(found), "0.62.1", "Windows"]
            return [sample]
        if "app_opened" in query:
            return [
                ["install-1", "2026-12-02T00:00:00Z", "0.62.0"],
                ["install-1", "2026-11-30T00:00:00Z", "0.61.0"],
            ]
        exited = [SESSION, iso(1000), "core_exited", None, "install-1", "Windows"]
        return [[*exited, "crashed", "1", "300", None, None]]

    def requests(self, fragment: str) -> list[tuple[str, dict[str, str]]]:
        """Returns the method and parameters of each request to a path fragment."""
        return [
            (method, dict(urllib.parse.parse_qsl(urllib.parse.urlsplit(url).query)))
            for method, url, _, _ in self.sent
            if fragment in urllib.parse.urlsplit(url).path
        ]

    def queries(self) -> dict[str, dict[str, Any]]:
        """Returns the values of each HogQL query by its first table filter."""
        out: dict[str, dict[str, Any]] = {}
        for _, _, body, _ in self.sent:
            if body is not None:
                assert body["query"]["kind"] == "HogQLQuery"
                values = body["query"]["values"]
                out[",".join(sorted(values)) or body["query"]["query"]] = values
        return out


@pytest.fixture
def posthog(monkeypatch: pytest.MonkeyPatch) -> FakePostHog:
    monkeypatch.setenv("POSTHOG_PERSONAL_API_KEY", KEY)
    return FakePostHog()


def run(fake: FakePostHog, out: Path, slept: list[float] | None = None) -> int:
    waits = [] if slept is None else slept
    return main([str(out)], fake, waits.append, lambda: 0.0)


def read(out: Path) -> str:
    return "".join(p.read_text() for p in sorted(out.rglob("*.json")))


class TestDecode:
    """Tests for decoding and replaying an rrweb recording."""

    def test_should_decode_the_gzip_fields_of_each_event(self) -> None:
        """Should turn each compressed field back into JSON."""
        events = parse_lines(JSONL)
        assert [w for w, _ in events] == ["w1"] * 5 + ["w2", "w1", "w1"]
        assert events[1][1]["data"]["node"] == DOCUMENT
        assert events[2][1]["data"]["texts"] == [{"id": 9, "value": "Stop task"}]
        assert events[3][1]["data"]["text"] == "42"

    def test_should_show_each_window_and_the_changes_around_a_moment(self) -> None:
        """Should give the text on screen, typed values and clicks included."""
        events = parse_lines(JSONL)
        [read] = replay(events, START, [START + 6500], {})
        assert read["second"] == 6
        assert read["windows"] == [
            {"window": "window 1", "last_event": 6.0, "text": SCREEN}
        ]
        assert [(c["second"], c["kind"], c["text"]) for c in read["changes"]] == [
            (4.0, "added", "Failed to start task"),
            (4.0, "added", "second"),
            (4.0, "added", "first"),
            (4.0, "text", "Stop task"),
            (5.0, "input", "42"),
            (6.0, "click", "Stop task"),
            (7.0, "console error", '"boom"'),
            (8.0, "removed", "Failed to start task"),
        ]

    @pytest.mark.parametrize(
        ("field", "reason"),
        [
            ("(\xb5/\xfd", "a field is not gzip"),
            ("’", "a field is not latin1 bytes"),
        ],
    )
    def test_should_reject_a_field_it_cannot_decode(
        self, field: str, reason: str
    ) -> None:
        """Should fail with a fixed reason that quotes nothing."""
        with pytest.raises(Unreadable, match=reason):
            parse_lines(json.dumps(["w1", {"type": 2, "timestamp": 1, "data": field}]))


class TestMain:
    """Tests a fetch end to end against a fake PostHog."""

    def test_should_send_the_key_only_in_the_header(
        self, posthog: FakePostHog, tmp_path: Path
    ) -> None:
        """Should authorize each request and put the key in no URL or body."""
        assert run(posthog, tmp_path) == 0
        for _, url, body, headers in posthog.sent:
            assert headers == {"Authorization": f"Bearer {KEY}"}
            assert KEY not in url + json.dumps(body)
        assert KEY not in read(tmp_path)

    def test_should_read_the_groups_and_members_of_each_scanner(
        self, posthog: FakePostHog, tmp_path: Path
    ) -> None:
        """Should ask for the top 10 groups by people and include routine crashes."""
        assert run(posthog, tmp_path) == 0
        week = {"date_from": "-7d"}
        top = {**week, "order": "people", "limit": "10"}
        routine = {"include_routine": "true"}
        assert posthog.requests("/api/projects/621680/vision/groups/") == [
            ("GET", {"scanner_id": PROBLEMS, **top}),
            ("GET", {"scanner_id": CRASHES, **top, **routine}),
        ]
        members = {"group": GROUP, **week, "status": "succeeded", "limit": "5"}
        path = "/api/projects/621680/vision/scanners/{}/observations/"
        assert posthog.requests(path.format(PROBLEMS)) == [("GET", members)]
        assert posthog.requests(path.format(CRASHES)) == [
            ("GET", {**members, **routine})
        ]
        groups = json.loads((tmp_path / "groups.json").read_text())
        [group, _] = [s["groups"][0] for s in groups["scanners"]]
        assert group["people"] == 2
        assert group["members"] == [
            {
                "observation": OBSERVATION,
                "session": SESSION,
                "tags": ["error-shown"],
                "confidence": 0.9,
                "text": "The task fails to start.",
                "key_moment": 6,
                "moments": [6],
            }
        ]

    def test_should_query_errors_and_session_events_with_values(
        self, posthog: FakePostHog, tmp_path: Path
    ) -> None:
        """Should pass IDs as HogQL values, never in the query text."""
        assert run(posthog, tmp_path) == 0
        assert {m for m, _ in posthog.requests("/api/projects/621680/query/")} == {
            "POST"
        }
        values = posthog.queries()
        assert values["issues"] == {"issues": [ERROR]}
        assert values["sessions"] == {"sessions": [SESSION]}
        assert values["installs"] == {"installs": ["install-1"]}
        errors = json.loads((tmp_path / "errors.json").read_text())
        frame = {"source": "assets/index.js", "line": 7}
        exception = {"type": "Error", "value": "boom", "frames": [frame]}
        sample = {"session": SESSION, "version": "0.62.1", "os": "Windows"}
        assert errors == {
            "issues": [
                {
                    "id": ERROR,
                    "people": 3,
                    "events": 9,
                    "samples": [{**sample, "exceptions": [exception], "second": 4}],
                }
            ]
        }

    def test_should_write_each_session_with_its_version_and_recording(
        self, posthog: FakePostHog, tmp_path: Path
    ) -> None:
        """Should take the version of the last launch before the session."""
        assert run(posthog, tmp_path) == 0
        assert posthog.requests(f"/session_recordings/{SESSION}/snapshots") == [
            ("GET", {"blob_v2": "true"}),
            ("GET", {"source": "blob_v2", "start_blob_key": "0", "end_blob_key": "0"}),
        ]
        session = json.loads((tmp_path / "sessions" / f"{SESSION}.json").read_text())
        assert session["version"] == "0.61.0"
        assert session["os"] == "Windows"
        assert session["recording"] == "read"
        exited = {"second": 1.0, "event": "core_exited", "reason": "crashed"}
        assert session["events"] == [
            {**exited, "exit_code": "1", "uptime_seconds": "300"}
        ]
        [moment] = session["moments"]
        assert moment["second"] == 6
        assert moment["windows"][0]["text"] == SCREEN

    def test_should_keep_no_person_and_print_counts_only(
        self, posthog: FakePostHog, tmp_path: Path, capsys: pytest.CaptureFixture[str]
    ) -> None:
        """Should drop each field that names a person, and log no recording text."""
        assert run(posthog, tmp_path) == 0
        bundle = read(tmp_path)
        assert not [p for p in PRIVATE if p in bundle]
        out = capsys.readouterr()
        assert out.out.splitlines() == [
            "error events: 1",
            "error issues: 1",
            "groups: 2",
            "members: 2",
            "recordings read: 1",
            "sessions: 1",
        ]
        assert "task" not in out.out + out.err

    def test_should_wait_out_a_rate_limit_and_a_server_error(
        self, posthog: FakePostHog, tmp_path: Path
    ) -> None:
        """Should wait the seconds that PostHog names, then back off."""
        posthog.fail = {"/vision/groups/": [429, 503]}
        slept: list[float] = []
        assert run(posthog, tmp_path, slept) == 0
        assert slept == [7.0, 2.0]

    def test_should_fail_on_a_rejected_request_and_write_nothing(
        self,
        posthog: FakePostHog,
        tmp_path: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should name the request and the status only."""
        posthog.fail = {"/query/": [403]}
        assert run(posthog, tmp_path) == 1
        assert capsys.readouterr().err == (
            "PostHog failed: error issues returned HTTP 403\n"
        )
        assert read(tmp_path) == ""

    def test_should_go_on_when_a_recording_is_gone(
        self, posthog: FakePostHog, tmp_path: Path
    ) -> None:
        """Should mark the session and write the rest of the bundle."""
        posthog.fail = {"/snapshots": [404]}
        assert run(posthog, tmp_path) == 0
        session = json.loads((tmp_path / "sessions" / f"{SESSION}.json").read_text())
        assert session["recording"] == "not read: the download failed"
        assert session["moments"] == []

    def test_should_go_on_when_a_recording_does_not_decode(
        self, posthog: FakePostHog, tmp_path: Path
    ) -> None:
        """Should give the fixed reason in the session file."""
        posthog.recording = json.dumps(["w1", event(0, 2, "(\xb5/\xfd")])
        assert run(posthog, tmp_path) == 0
        session = json.loads((tmp_path / "sessions" / f"{SESSION}.json").read_text())
        assert session["recording"] == "not read: a field is not gzip"

    def test_should_print_only_the_type_of_an_unexpected_error(
        self,
        posthog: FakePostHog,
        tmp_path: Path,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        """Should keep the response out of the public log."""
        posthog.groups = b"<html>a channel name</html>"
        assert run(posthog, tmp_path) == 1
        assert capsys.readouterr().err == "Failed with JSONDecodeError.\n"


class TestWorkflow:
    """Tests that the agent never holds the PostHog key."""

    def test_should_give_the_key_only_to_the_step_before_the_checkout(self) -> None:
        """Should read PostHog with this revision's script, and give the agent only
        the directory."""
        workflow = yaml.safe_load((WORKFLOWS / "agent.yaml").read_text())
        job = workflow["jobs"]["run"]
        names = [s.get("name") for s in job["steps"]]
        holders = [
            s["name"] for s in job["steps"] if "POSTHOG_PERSONAL_API_KEY" in str(s)
        ]
        assert holders == ["Read PostHog"]
        read_at = names.index("Read PostHog")
        assert read_at < names.index("Check out the pull request")
        assert read_at < names.index("Run the agent")
        assert "POSTHOG_DIR=" in job["steps"][read_at]["run"]
        agent = job["steps"][names.index("Run the agent")]
        assert "POSTHOG" not in str(agent) + str(job.get("env"))

    def test_should_run_the_fetch_script_for_the_recording_triage(self) -> None:
        """Should pass the script, which then needs a recipient."""
        workflow = yaml.safe_load((WORKFLOWS / "agent.replays.yaml").read_text())
        triage = workflow["jobs"]["triage"]["with"]
        assert triage["posthog"] == ".github/scripts/replays_fetch.py"
        assert triage["recipient"] != ""
