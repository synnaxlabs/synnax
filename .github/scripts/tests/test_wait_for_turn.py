#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import http.client
import io
import json
import sys
import urllib.parse
import urllib.request
from collections.abc import Callable
from email.message import Message
from pathlib import Path
from typing import Any
from urllib.error import HTTPError, URLError

import pytest

import wait_for_turn
from wait_for_turn import GitHub, Http, Transient

INTEGRATION = "Integration"
GATE = "Integration / Wait for turn"
CONSOLE = "Integration / Test (ubuntu) / console"


def entry(position: int, *, sha: str, state: str = "AWAITING_CHECKS") -> dict[str, Any]:
    return {"position": position, "state": state, "headCommit": {"oid": sha}}


class FakeAPI:
    """Answers GitHub API requests from a merge queue and a table of CI jobs."""

    def __init__(self, entries: list[dict[str, Any]]) -> None:
        self.entries = entries
        self.job_table: dict[str, dict[str, dict[str, Any]]] = {}
        self.failures: list[Exception] = []
        self.queue_calls = 0
        self.rest: list[str] = []

    def report(self) -> None:
        pass

    def __call__(self, url: str, body: dict[str, Any] | None) -> Any:
        if self.failures:
            raise self.failures.pop(0)
        if body is not None:
            self.queue_calls += 1
            nodes = {"nodes": self.entries}
            return {"data": {"repository": {"mergeQueue": {"entries": nodes}}}}
        parsed = urllib.parse.urlparse(url)
        params = urllib.parse.parse_qs(parsed.query)
        self.rest.append(parsed.path.rsplit("/", 1)[-1])
        if parsed.path.endswith("/check-runs"):
            sha = parsed.path.split("/")[-2]
            name = params["check_name"][0]
            job = self.job_table.get(sha, {}).get(name)
            return {"check_runs": [{"name": name, **job}] if job else []}
        if "head_sha" in params:
            sha = params["head_sha"][0]
            if sha not in self.job_table:
                return {"workflow_runs": []}
            runs = [{"id": 1, "name": "Deploy"}, {"id": ord(sha), "name": "CI"}]
            return {"workflow_runs": runs}
        sha = chr(int(parsed.path.split("/")[-2]))
        jobs = [{"name": n, **j} for n, j in self.job_table[sha].items()]
        page = int(params["page"][0])
        return {"jobs": jobs[(page - 1) * 100 : page * 100]}

    def set_job(
        self, sha: str, *, name: str, status: str, conclusion: str | None = None
    ) -> None:
        job = {"status": status, "conclusion": conclusion}
        self.job_table.setdefault(sha, {})[name] = job

    def pass_gate(self, sha: str) -> None:
        self.set_job(sha, name=GATE, status="completed", conclusion="success")
        self.set_job(sha, name=CONSOLE, status="queued")


def github(api: FakeAPI) -> GitHub:
    return GitHub(repository="synnaxlabs/synnax", request=api)


class TestReady:
    """Tests for when a group may queue its test bot jobs."""

    def test_should_admit_a_group_within_the_slots(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        assert wait_for_turn.ready(github(api), sha="b", slots=2)

    def test_should_hold_a_group_past_the_slots(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        assert not wait_for_turn.ready(github(api), sha="b", slots=1)

    def test_should_rank_only_groups_waiting_for_checks(self) -> None:
        api = FakeAPI(
            [
                entry(1, sha="a", state="MERGEABLE"),
                entry(2, sha="b"),
                entry(3, sha="c", state="QUEUED"),
            ]
        )
        assert wait_for_turn.ready(github(api), sha="b", slots=1)

    def test_should_admit_a_group_once_the_group_ahead_queued_its_jobs(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b"), entry(3, sha="c")])
        api.pass_gate("b")
        assert wait_for_turn.ready(github(api), sha="c", slots=1)

    def test_should_hold_a_group_until_the_group_ahead_queued_its_jobs(
        self,
    ) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="completed", conclusion="success")
        api.set_job("a", name=CONSOLE, status="pending")
        assert not wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_hold_a_group_while_the_group_ahead_waits_at_its_gate(
        self,
    ) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        assert not wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_admit_a_group_behind_one_whose_gate_was_cancelled(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="completed", conclusion="cancelled")
        assert wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_hold_a_group_behind_one_that_runs_the_old_job_names(
        self,
    ) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job(
            "a",
            name="integration / Wait for turn",
            status="completed",
            conclusion="success",
        )
        api.set_job("a", name="integration / Test (ubuntu) / console", status="pending")
        assert not wait_for_turn.ready(github(api), sha="b", slots=0)
        api.set_job("a", name="integration / Test (ubuntu) / console", status="queued")
        assert wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_admit_a_group_behind_one_with_no_old_integration_job(
        self,
    ) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name="integration", status="completed", conclusion="skipped")
        assert wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_admit_a_group_behind_one_with_no_integration_suite(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=INTEGRATION, status="completed", conclusion="skipped")
        assert wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_check_the_group_past_one_with_no_integration_suite(
        self,
    ) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b"), entry(3, sha="c")])
        api.set_job("a", name=GATE, status="in_progress")
        api.set_job("b", name=INTEGRATION, status="completed", conclusion="skipped")
        assert not wait_for_turn.ready(github(api), sha="c", slots=1)
        api.pass_gate("a")
        assert wait_for_turn.ready(github(api), sha="c", slots=1)

    def test_should_admit_a_group_when_no_group_ahead_runs_the_suite(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b"), entry(3, sha="c")])
        api.set_job("a", name=INTEGRATION, status="completed", conclusion="skipped")
        api.set_job("b", name=INTEGRATION, status="completed", conclusion="skipped")
        assert wait_for_turn.ready(github(api), sha="c", slots=0)

    def test_should_hold_a_group_behind_one_whose_run_has_not_started(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        assert not wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_read_every_page_of_jobs(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        for i in range(150):
            api.set_job("a", name=f"job {i}", status="completed", conclusion="success")
        api.pass_gate("a")
        assert wait_for_turn.ready(github(api), sha="b", slots=0)

    def test_should_exit_when_the_group_left_the_queue(self) -> None:
        api = FakeAPI([entry(1, sha="a")])
        with pytest.raises(SystemExit, match="left the queue"):
            wait_for_turn.ready(github(api), sha="b", slots=1)

    def test_should_raise_a_query_error(self) -> None:
        def request(url: str, body: dict[str, Any] | None) -> Any:
            return {"errors": [{"type": "X"}]}

        with pytest.raises(RuntimeError, match="merge queue query failed"):
            GitHub(repository="synnaxlabs/synnax", request=request).queue()


class TestRequests:
    """Tests for the REST requests that each poll makes."""

    def test_should_read_only_the_gate_once_the_jobs_showed_it(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        gh = github(api)
        assert not wait_for_turn.ready(gh, sha="b", slots=0)
        assert api.rest == ["runs", "jobs"]
        api.rest.clear()
        assert not wait_for_turn.ready(gh, sha="b", slots=0)
        assert api.rest == ["check-runs"]

    def test_should_read_the_jobs_when_the_gate_passed(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        gh = github(api)
        assert not wait_for_turn.ready(gh, sha="b", slots=0)
        api.set_job("a", name=GATE, status="completed", conclusion="success")
        api.set_job("a", name=CONSOLE, status="pending")
        assert not wait_for_turn.ready(gh, sha="b", slots=0)
        api.set_job("a", name=CONSOLE, status="queued")
        api.rest.clear()
        assert wait_for_turn.ready(gh, sha="b", slots=0)
        assert api.rest == ["check-runs", "jobs"]

    @pytest.mark.parametrize("conclusion", ["failure", "cancelled", "skipped"])
    def test_should_admit_on_a_gate_that_did_not_pass_without_the_jobs(
        self, conclusion: str
    ) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        gh = github(api)
        assert not wait_for_turn.ready(gh, sha="b", slots=0)
        api.set_job("a", name=GATE, status="completed", conclusion=conclusion)
        api.rest.clear()
        assert wait_for_turn.ready(gh, sha="b", slots=0)
        assert api.rest == ["check-runs"]

    def test_should_hold_when_the_gate_check_run_is_missing(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        gh = github(api)
        assert not wait_for_turn.ready(gh, sha="b", slots=0)
        del api.job_table["a"][GATE]
        assert not wait_for_turn.ready(gh, sha="b", slots=0)

    def test_should_read_a_group_that_skips_the_suite_once(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b"), entry(3, sha="c")])
        api.set_job("a", name=GATE, status="in_progress")
        api.set_job("b", name=INTEGRATION, status="completed", conclusion="skipped")
        gh = github(api)
        assert not wait_for_turn.ready(gh, sha="c", slots=1)
        api.rest.clear()
        assert not wait_for_turn.ready(gh, sha="c", slots=1)
        assert api.rest == ["check-runs"]


class TestWait:
    """Tests for the poll loop."""

    def test_should_poll_until_the_group_ahead_queued_its_jobs(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        sleeps: list[float] = []

        def sleep(seconds: float) -> None:
            sleeps.append(seconds)
            api.pass_gate("a")

        wait_for_turn.wait(github(api), sha="b", slots=1, sleep=sleep)
        assert sleeps == [wait_for_turn.POLL_SECONDS]
        assert api.queue_calls == 2

    def test_should_go_on_after_the_longest_wait(self) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.set_job("a", name=GATE, status="in_progress")
        now = [0.0]

        def sleep(seconds: float) -> None:
            now[0] += seconds

        wait_for_turn.wait(
            github(api), sha="b", slots=1, sleep=sleep, clock=lambda: now[0]
        )
        assert now[0] == wait_for_turn.MAX_WAIT_SECONDS
        assert api.queue_calls == wait_for_turn.MAX_WAIT_SECONDS // 30

    def test_should_back_off_on_a_rate_limit(self) -> None:
        api = FakeAPI([entry(1, sha="a")])
        api.failures = [Transient("x"), Transient("x")]
        sleeps: list[float] = []
        wait_for_turn.wait(github(api), sha="a", slots=1, sleep=sleeps.append)
        assert sleeps == [60, 120]

    def test_should_keep_waiting_after_a_server_error_and_a_broken_read(
        self,
    ) -> None:
        api = FakeAPI([entry(1, sha="a"), entry(2, sha="b")])
        api.pass_gate("a")
        failures: list[Exception] = [
            HTTPError("url", 502, "Bad Gateway", Message(), None),
            http.client.IncompleteRead(b"", 298067),
        ]

        class Response(io.BytesIO):
            def read(self, *args: Any) -> bytes:
                if failures:
                    raise failures.pop(0)
                return super().read(*args)

        def urlopen(req: urllib.request.Request, **_: object) -> Response:
            if failures and isinstance(failures[0], HTTPError):
                raise failures.pop(0)
            body: dict[str, Any] | None = {} if req.data is not None else None
            return Response(json.dumps(api(req.full_url, body)).encode())

        request = Http(token="token", urlopen=urlopen)
        gh = GitHub(repository="synnaxlabs/synnax", request=request)
        sleeps: list[float] = []
        wait_for_turn.wait(gh, sha="b", slots=0, sleep=sleeps.append)
        assert sleeps == [60, 120]

    def test_should_raise_an_error_that_is_not_transient(self) -> None:
        api = FakeAPI([entry(1, sha="a")])
        api.failures = [HTTPError("url", 401, "Unauthorized", Message(), None)]
        with pytest.raises(HTTPError):
            wait_for_turn.wait(github(api), sha="a", slots=1, sleep=lambda _: None)


class TestHttp:
    """Tests for which HTTP failures count as transient."""

    @pytest.mark.parametrize(
        ("code", "header", "value"),
        [
            (403, "Retry-After", "60"),
            (403, "X-RateLimit-Remaining", "0"),
            (502, "", ""),
        ],
    )
    def test_should_treat_rate_limits_and_server_errors_as_transient(
        self, code: int, header: str, value: str
    ) -> None:
        headers = Message()
        if header:
            headers[header] = value

        def urlopen(*_: object, **__: object) -> None:
            raise HTTPError("url", code, "error", headers, None)

        with pytest.raises(Transient):
            Http(token="token", urlopen=urlopen)("https://api.github.com", None)

    @pytest.mark.parametrize("code", [401, 403, 404, 422])
    def test_should_raise_a_client_error_that_is_not_a_rate_limit(
        self, code: int
    ) -> None:
        def urlopen(*_: object, **__: object) -> None:
            raise HTTPError("url", code, "error", Message(), None)

        with pytest.raises(HTTPError):
            Http(token="token", urlopen=urlopen)("https://api.github.com", None)

    @pytest.mark.parametrize(
        "error",
        [
            URLError("Name or service not known"),
            TimeoutError("timed out"),
            ConnectionResetError("Connection reset by peer"),
            http.client.RemoteDisconnected("Remote end closed connection"),
        ],
    )
    def test_should_treat_a_failed_connection_as_transient(
        self, error: Exception
    ) -> None:
        def urlopen(*_: object, **__: object) -> None:
            raise error

        with pytest.raises(Transient, match="network error"):
            Http(token="token", urlopen=urlopen)("https://api.github.com", None)

    @pytest.mark.parametrize(
        "error",
        [
            http.client.IncompleteRead(b"", 298067),
            ConnectionResetError("Connection reset by peer"),
        ],
    )
    def test_should_treat_a_body_that_ends_early_as_transient(
        self, error: Exception
    ) -> None:
        class Response(io.BytesIO):
            def read(self, *_: object) -> bytes:
                raise error

        def urlopen(*_: object, **__: object) -> Response:
            return Response()

        with pytest.raises(Transient, match="network error"):
            Http(token="token", urlopen=urlopen)("https://api.github.com", None)

    def test_should_treat_a_truncated_body_as_transient(self) -> None:
        def urlopen(*_: object, **__: object) -> io.BytesIO:
            return io.BytesIO(b'{"jobs": [')

        with pytest.raises(Transient, match="network error"):
            Http(token="token", urlopen=urlopen)("https://api.github.com", None)

    def test_should_decode_a_full_body(self) -> None:
        def urlopen(*_: object, **__: object) -> io.BytesIO:
            return io.BytesIO(b'{"jobs": []}')

        resp = Http(token="token", urlopen=urlopen)("https://api.github.com", None)
        assert resp == {"jobs": []}


class TestHttpCount:
    """Tests for the count of REST requests and its report."""

    @staticmethod
    def urlopen(left: str) -> Callable[..., io.BytesIO]:
        class Response(io.BytesIO):
            headers = Message()

        Response.headers["X-RateLimit-Remaining"] = left
        Response.headers["X-RateLimit-Used"] = str(15000 - int(left))

        def urlopen(*_: object, **__: object) -> io.BytesIO:
            return Response(b"{}")

        return urlopen

    def test_should_count_rest_requests_but_not_graphql(self) -> None:
        http = Http(token="token", urlopen=self.urlopen("14000"))
        http("https://api.github.com/repos/a/b/actions/runs", None)
        http("https://api.github.com/graphql", {"query": ""})
        http("https://api.github.com/repos/a/b/actions/runs", None)
        assert http.rest_calls == 2
        assert http.limits == "remaining=14000 used=1000"

    def test_should_count_a_failed_request(self) -> None:
        def urlopen(*_: object, **__: object) -> None:
            raise HTTPError("url", 404, "error", Message(), None)

        http = Http(token="token", urlopen=urlopen)
        with pytest.raises(HTTPError):
            http("https://api.github.com/repos/a/b", None)
        assert http.rest_calls == 1

    def test_should_add_the_count_to_the_job_total(
        self,
        tmp_path: Path,
        monkeypatch: pytest.MonkeyPatch,
        capsys: pytest.CaptureFixture[str],
    ) -> None:
        monkeypatch.setenv("RUNNER_TEMP", str(tmp_path))
        (tmp_path / "gh_rest_calls").write_text("3\n")
        http = Http(token="token", urlopen=self.urlopen("900"))
        http("https://api.github.com/repos/a/b", None)
        http.report()
        assert capsys.readouterr().err == "gh-rest: job=4 remaining=900 used=14100\n"
        assert (tmp_path / "gh_rest_calls").read_text() == "3\n1\n"


class TestMain:
    """Tests the command line entry point."""

    @pytest.fixture
    def tokens(self, monkeypatch: pytest.MonkeyPatch) -> list[str]:
        sent: list[str] = []

        def http(*, token: str) -> FakeAPI:
            sent.append(token)
            return FakeAPI([entry(1, sha="a"), entry(2, sha="b")])

        monkeypatch.setattr(wait_for_turn, "Http", http)
        monkeypatch.setenv("GITHUB_REPOSITORY", "synnaxlabs/synnax")
        monkeypatch.setenv("GH_TOKEN", "token")
        return sent

    def test_should_return_when_the_group_is_within_the_slots(
        self, tokens: list[str], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(sys, "argv", ["wait_for_turn.py", "b", "2"])
        wait_for_turn.main()
        assert tokens == ["token"]

    def test_should_exit_when_the_group_is_not_in_the_queue(
        self, tokens: list[str], monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(sys, "argv", ["wait_for_turn.py", "z", "1"])
        with pytest.raises(SystemExit, match="merge group z left the queue"):
            wait_for_turn.main()
