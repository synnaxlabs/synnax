#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import io
import json
import subprocess
from pathlib import Path
from typing import Any

import pytest

from review.actions import (
    BUDGET,
    LOG_BYTES,
    MATCHES,
    RUNS,
    Actions,
    config,
    handle,
    serve,
)

REPO = "synnaxlabs/synnax"


class FakeGH:
    """Returns out for each call, and records the arguments of each call."""

    def __init__(self, *out: str) -> None:
        self.out = list(out)
        self.calls: list[tuple[str, ...]] = []

    def __call__(self, *args: str, stdin: str | None = None) -> str:
        self.calls.append(args)
        return self.out.pop(0) if self.out else ""


def actions(*out: str) -> tuple[Actions, FakeGH]:
    gh = FakeGH(*out)
    return Actions(repo=REPO, gh=gh), gh


def call(a: Actions, name: str, **args: object) -> dict[str, object]:
    message = {
        "id": 1,
        "method": "tools/call",
        "params": {"name": name, "arguments": args},
    }
    reply = handle(a, message)
    assert reply is not None
    result: dict[str, object] = reply["result"]
    return result


class TestRuns:
    """Tests the tool that lists workflow runs."""

    def test_should_filter_one_workflow_with_query_fields(self) -> None:
        a, gh = actions()
        a.runs(workflow="test.yaml", status="failure", created=">=2026-11-25")
        [args] = gh.calls
        assert args[:4] == (
            "api",
            "-X",
            "GET",
            f"repos/{REPO}/actions/workflows/test.yaml/runs",
        )
        assert "status=failure" in args
        assert "created=>=2026-11-25" in args
        assert not any(x.startswith("branch=") for x in args)

    @pytest.mark.parametrize(("limit", "per"), [(500, RUNS), (0, 1), (7, 7)])
    def test_should_cap_the_number_of_runs(self, limit: int, per: int) -> None:
        a, gh = actions()
        a.runs(limit=limit)
        assert f"per_page={per}" in gh.calls[0]

    def test_should_split_the_runs_only_on_newlines(self) -> None:
        a, _ = actions('{"id": 1, "branch": "a\u2028b"}\n{"id": 2}\n')
        assert a.runs() == [{"id": 1, "branch": "a\u2028b"}, {"id": 2}]

    @pytest.mark.parametrize(
        "args",
        [{"workflow": "../pulls"}, {"created": "yesterday"}, {"workflow": "a b"}],
    )
    def test_should_reject_a_bad_filter(self, args: dict[str, Any]) -> None:
        a, gh = actions()
        with pytest.raises(ValueError, match="is not a"):
            a.runs(**args)
        assert gh.calls == []


class TestJobsAndAnnotations:
    """Tests the tools that read the jobs of one run."""

    def test_should_list_the_jobs_of_a_run(self) -> None:
        a, gh = actions('{"id": 9, "failed": ["Install"]}\n')
        assert a.jobs(42) == [{"id": 9, "failed": ["Install"]}]
        assert f"repos/{REPO}/actions/runs/42/jobs" in gh.calls[0]

    def test_should_query_the_annotations_of_the_check_suite_of_a_run(self) -> None:
        a, gh = actions("CS_1\n", '{"job": 9, "annotations": [{"message": "404"}]}\n')
        assert a.annotations(42) == [{"job": 9, "annotations": [{"message": "404"}]}]
        run, query = gh.calls
        assert run[1] == f"repos/{REPO}/actions/runs/42"
        assert query[3].startswith("query=query(")
        assert "id=CS_1" in query


class TestLog:
    """Tests the tool that reads a job log."""

    def test_should_return_the_tail_of_the_log_within_the_cap(self) -> None:
        a, _ = actions("x" * (LOG_BYTES + 10) + "end")
        out = a.log(9, tail=10 * LOG_BYTES)
        assert len(out.encode()) == LOG_BYTES
        assert out.endswith("end")

    def test_should_return_the_numbered_lines_that_match(self) -> None:
        a, _ = actions("ok\nfetch nodejs.org\u2028failed\nok\nfetch nodejs.org\n")
        assert a.log(9, pattern="nodejs") == (
            "2: fetch nodejs.org\u2028failed\n4: fetch nodejs.org"
        )

    def test_should_cap_the_lines_that_match(self) -> None:
        a, _ = actions("\n".join(["error " + "e" * 1000] * (MATCHES + 5)))
        lines = a.log(9, pattern="error").split("\n")
        assert len(lines) == MATCHES + 1
        assert lines[-1] == "5 more lines match."
        assert len(lines[0]) < 500

    def test_should_drop_the_terminal_colors(self) -> None:
        a, gh = actions("\x1b[36;1mfetch\x1b[0m done")
        assert a.log(9) == "fetch done"
        assert "--allow-escape-sequences" in gh.calls[0]

    def test_should_reject_a_bad_pattern(self) -> None:
        a, _ = actions("log")
        with pytest.raises(ValueError, match="pattern"):
            a.log(9, pattern="(")


class TestServer:
    """Tests the MCP messages of the server."""

    def test_should_list_the_tools(self) -> None:
        a, _ = actions()
        reply = handle(a, {"id": 1, "method": "tools/list"})
        assert reply is not None
        names = [t["name"] for t in reply["result"]["tools"]]
        assert names == ["runs", "jobs", "annotations", "log"]

    def test_should_not_answer_a_notification(self) -> None:
        a, _ = actions()
        assert handle(a, {"method": "notifications/initialized"}) is None

    def test_should_answer_an_unknown_method_with_an_error(self) -> None:
        a, _ = actions()
        reply = handle(a, {"id": 3, "method": "resources/list"})
        assert reply is not None
        assert reply["error"]["code"] == -32601

    @pytest.mark.parametrize(
        ("name", "args"), [("write", {}), ("jobs", {"run": "x"}), ("jobs", {"pr": 1})]
    )
    def test_should_answer_a_bad_call_with_a_tool_error(
        self, name: str, args: dict[str, object]
    ) -> None:
        a, _ = actions()
        assert call(a, name, **args)["isError"] is True

    def test_should_answer_a_failed_gh_call_with_a_tool_error(self) -> None:
        def gh(*args: str, stdin: str | None = None) -> str:
            raise subprocess.CalledProcessError(1, ["gh", *args])

        assert call(Actions(repo=REPO, gh=gh), "jobs", run=1)["isError"] is True

    def test_should_stop_calling_gh_after_the_budget(self) -> None:
        a, gh = actions()
        for _ in range(BUDGET):
            assert call(a, "jobs", run=1)["isError"] is False
        result = call(a, "jobs", run=1)
        assert result["isError"] is True
        assert "spent" in json.dumps(result)
        assert len(gh.calls) == BUDGET

    def test_should_answer_each_line_of_stdin(self) -> None:
        a, _ = actions('{"id": 5}\n')
        out = io.StringIO()
        lines = [
            b'{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {}}\n',
            b"\n",
            b'{"jsonrpc": "2.0", "method": "notifications/initialized"}\n',
            b'{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": '
            b'{"name": "runs", "arguments": {"limit": 1}}}\n',
        ]
        serve(a, lines, out)
        init, runs = (json.loads(r) for r in out.getvalue().split("\n") if r)
        assert init["result"]["capabilities"] == {"tools": {}}
        assert runs["result"]["content"][0]["text"] == '[{"id": 5}]'


class TestConfig:
    """Tests the MCP config that starts the server."""

    def test_should_give_the_token_only_to_the_server(self, tmp_path: Path) -> None:
        path = tmp_path / "mcp.json"
        config(path, {"GH_TOKEN": "t", "GITHUB_REPOSITORY": REPO, "PATH": "/bin"})
        server = json.loads(path.read_text())["mcpServers"]["actions"]
        assert server["args"] == ["-m", "review.actions"]
        assert server["env"]["GH_TOKEN"] == "t"
        assert server["env"]["GITHUB_REPOSITORY"] == REPO
