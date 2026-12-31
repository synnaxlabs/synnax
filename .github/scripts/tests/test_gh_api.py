#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import subprocess
from pathlib import Path

import pytest
from scripts_common import FakeGH, stub_env, write_stubs

SCRIPT = Path(__file__).resolve().parents[1] / "gh_api.sh"
EMPTY = "unexpected end of JSON input"
TEXT = "invalid character 'S' looking for beginning of value"


@pytest.fixture
def gh(tmp_path: Path) -> FakeGH:
    return FakeGH(tmp_path)


def execute(env: dict[str, str], *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run([str(SCRIPT), *args], env=env, capture_output=True, text=True)


def run(gh: FakeGH, *args: str) -> subprocess.CompletedProcess[str]:
    return execute(stub_env(gh.bin_dir, GH_API_RETRY_DELAY="0"), *args)


class TestGhAPI:
    def test_passes_a_success_through(self, gh: FakeGH) -> None:
        """Should print the response of the one call it makes."""
        gh.serve("api */pulls/7", {"state": "open"})
        result = run(gh, "repos/a/b/pulls/7", "--jq", ".state")
        assert result.returncode == 0
        assert result.stdout == "open\n"
        assert gh.calls() == [["api", "repos/a/b/pulls/7", "--jq", ".state"]]

    @pytest.mark.parametrize("failures", [1, 2])
    def test_retries_an_empty_response(self, gh: FakeGH, failures: int) -> None:
        """Should print only the response of the attempt that succeeds."""
        gh.serve("api */pulls/7", {"state": "open"})
        gh.fail("api */pulls/7", EMPTY, times=failures)
        result = run(gh, "repos/a/b/pulls/7", "--jq", ".state")
        assert result.returncode == 0
        assert result.stdout == "open\n"
        assert EMPTY not in result.stderr
        assert len(gh.calls()) == failures + 1

    def test_retries_a_plain_text_response(self, gh: FakeGH) -> None:
        """Should retry a response body that is not JSON."""
        gh.serve("api */pulls/7", {"state": "open"})
        gh.fail("api */pulls/7", TEXT)
        result = run(gh, "repos/a/b/pulls/7", "--jq", ".state")
        assert result.returncode == 0
        assert result.stdout == "open\n"
        assert TEXT not in result.stderr
        assert len(gh.calls()) == 2

    def test_gives_up_after_five_attempts(self, gh: FakeGH) -> None:
        """Should fail with gh's error and status 75 when every attempt gets an empty
        response."""
        gh.serve("api */pulls/7", {"state": "open"})
        gh.fail("api */pulls/7", EMPTY, times=5)
        result = run(gh, "repos/a/b/pulls/7")
        assert result.returncode == 75
        assert result.stdout == ""
        assert result.stderr.endswith(f"{EMPTY}\n")
        assert len(gh.calls()) == 5

    def test_keeps_a_real_error_loud(self, gh: FakeGH) -> None:
        """Should fail at once with gh's error when GitHub rejects the request."""
        gh.serve("api */pulls/7", {"state": "open"})
        gh.fail("api */pulls/7", "gh: Not Found (HTTP 404)")
        result = run(gh, "repos/a/b/pulls/7")
        assert result.returncode == 1
        assert result.stderr == "gh: Not Found (HTTP 404)\n"
        assert len(gh.calls()) == 1

    def test_keeps_an_error_body_out_of_stdout(self, tmp_path: Path) -> None:
        """Should print the body of a failed call to stderr, not stdout."""
        body = '{"message":"API rate limit exceeded for installation"}'
        gh = f"#!/bin/sh\necho '{body}'\necho 'gh: limit' >&2\nexit 1\n"
        write_stubs(tmp_path, {"gh": gh})
        env = stub_env(tmp_path)
        result = execute(env, "repos/a/b/pulls/7")
        assert result.returncode == 1
        assert result.stdout == ""
        assert result.stderr == f"{body}\ngh: limit\n"

    @pytest.mark.parametrize(
        "error",
        [
            "gh: Server Error (HTTP 500)",
            "could not create workflow dispatch event: HTTP 502 (https://x/dispatches)",
            'Post "https://x": dial tcp: lookup api.github.com: no such host',
            "read tcp 10.0.0.1:443: read: connection reset by peer",
            'Post "https://x": dial tcp 140.82.112.6:443: i/o timeout',
            'Post "https://x": net/http: TLS handshake timeout',
            'Post "https://x": unexpected EOF',
            "stream error: stream ID 1; CANCEL; received from peer",
            "error connecting to api.github.com",
            "gh: Something went wrong while executing your query. This may be the "
            "result of a timeout, or it could be a GitHub bug.",
            "gh: We couldn't respond to your request in time. Sorry about that.",
        ],
    )
    def test_retries_a_server_or_network_error(self, gh: FakeGH, error: str) -> None:
        """Should retry an HTTP 5xx or network failure and print the success."""
        gh.serve("api */dispatches")
        gh.fail("api */dispatches", error)
        result = run(gh, "repos/a/b/actions/workflows/c.yaml/dispatches", "-X", "POST")
        assert result.returncode == 0
        assert error not in result.stderr
        assert len(gh.calls()) == 2

    @pytest.mark.parametrize(("failures", "code"), [(1, 0), (5, 1)])
    def test_retries_a_false_missing_trigger(
        self, gh: FakeGH, failures: int, code: int
    ) -> None:
        """Should retry a missing dispatch trigger, and exit with gh's code when it
        lasts."""
        error = "gh: Workflow does not have 'workflow_dispatch' trigger (HTTP 422)"
        gh.serve("api */dispatches")
        gh.fail("api */dispatches", error, times=failures)
        result = run(gh, "repos/a/b/actions/workflows/c.yaml/dispatches", "-X", "POST")
        assert result.returncode == code
        assert (error in result.stderr) == (code != 0)
        assert len(gh.calls()) == min(failures + 1, 5)

    def test_fails_a_client_error_at_once(self, gh: FakeGH) -> None:
        """Should not retry a 4xx, even one whose text holds 500."""
        error = "gh: Validation Failed (HTTP 422): input is over 500 characters"
        gh.serve("api */dispatches")
        gh.fail("api */dispatches", error)
        result = run(gh, "repos/a/b/actions/workflows/c.yaml/dispatches", "-X", "POST")
        assert result.returncode == 1
        assert result.stderr == f"{error}\n"
        assert len(gh.calls()) == 1


class TestCount:
    """Tests for the count of REST requests in GitHub Actions."""

    @staticmethod
    def fake(tmp_path: Path, script: str) -> dict[str, str]:
        bin_dir = write_stubs(tmp_path / "bin", {"gh": f"#!/bin/sh\n{script}\n"})
        return stub_env(
            bin_dir,
            GITHUB_ACTIONS="true",
            RUNNER_TEMP=str(tmp_path),
            GH_API_RETRY_DELAY="0",
        )

    def test_retries_a_false_missing_trigger(self, tmp_path: Path) -> None:
        """Should retry a missing dispatch trigger that has the status 422."""
        seen = tmp_path / "seen"
        script = (
            f"if [ -e '{seen}' ]; then {self.page(900, 'ok')}; exit; fi\n"
            f"touch '{seen}'\n"
            "printf 'HTTP/2.0 422 Unprocessable Entity\\n\\r\\n{}\\n'\n"
            "echo \"gh: Workflow does not have 'workflow_dispatch' trigger"
            ' (HTTP 422)" >&2\nexit 1'
        )
        result = execute(self.fake(tmp_path, script), "repos/a/b/dispatches")
        assert result.returncode == 0, result.stderr
        assert result.stdout == "ok\n"

    @staticmethod
    def page(left: int, body: str) -> str:
        return (
            "printf 'HTTP/2.0 200 OK\\nX-Ratelimit-Remaining: "
            f"{left}\\r\\nX-Ratelimit-Used: {15000 - left}\\r\\n\\r\\n"
            f"{body}\\n'"
        )

    def test_strips_only_the_leading_headers(self, tmp_path: Path) -> None:
        """Should keep a body line that looks like a status line, and add the request
        to the job total."""
        body = "a\\nHTTP/1.1 502 Bad Gateway\\nb\\n\\nc"
        env = self.fake(tmp_path, self.page(900, body))
        (tmp_path / "gh_rest_calls").write_text("5\n")
        result = execute(env, "repos/a/b/pulls/7", "--jq", ".body")
        assert result.returncode == 0
        assert result.stdout == "a\nHTTP/1.1 502 Bad Gateway\nb\n\nc\n"
        assert result.stderr == "gh-rest: job=6 remaining=900 used=14100\n"

    def test_skips_a_graphql_call(self, tmp_path: Path) -> None:
        """Should not count a GraphQL call, which has its own budget."""
        result = execute(self.fake(tmp_path, 'echo "$@"'), "graphql", "-f", "query={}")
        assert result.returncode == 0
        assert result.stdout == "api graphql -f query={}\n"
        assert result.stderr == ""

    def test_counts_a_retried_request(self, tmp_path: Path) -> None:
        """Should count each attempt that reached GitHub."""
        marker = tmp_path / "failed"
        script = (
            f"if [ ! -e {marker} ]; then touch {marker}; "
            "printf 'HTTP/2.0 502 Bad Gateway\\n\\r\\n'; "
            "echo 'gh: Server Error (HTTP 502)' >&2; exit 1; fi\n"
            f"{self.page(800, 'ok')}"
        )
        result = execute(self.fake(tmp_path, script), "repos/a/b/pulls/7")
        assert result.returncode == 0
        assert result.stdout == "ok\n"
        assert "gh-rest: job=2 remaining=800 used=14200\n" in result.stderr

    @pytest.mark.parametrize(
        "args",
        [["--paginate", "--slurp"], ["--paginate"], ["--paginate", "--jq", "."]],
        ids=["slurp", "raw", "jq"],
    )
    def test_counts_a_call_without_headers_as_one(
        self, tmp_path: Path, args: list[str]
    ) -> None:
        """Should leave out --include where gh prints headers among the body lines."""
        result = execute(self.fake(tmp_path, 'echo "$@"'), "repos/a/b/pulls", *args)
        assert result.returncode == 0
        assert result.stdout == f"api repos/a/b/pulls {' '.join(args)}\n"
        assert result.stderr == "gh-rest: job=1 remaining= used=\n"

    @pytest.mark.parametrize(
        ("status", "code", "calls"), [(404, 1, 1), (422, 1, 1), (502, 75, 5)]
    )
    def test_reads_the_status_of_an_empty_error(
        self, tmp_path: Path, status: int, code: int, calls: int
    ) -> None:
        """Should retry only a 5xx and name the status that gh leaves out."""
        script = (
            f"printf 'HTTP/2.0 {status} Error\\n\\r\\n'; "
            "echo 'unexpected end of JSON input' >&2; exit 1"
        )
        result = execute(self.fake(tmp_path, script), "repos/a/b/pulls/7")
        assert result.returncode == code
        assert result.stderr.endswith(f"gh: (HTTP {status})\n")
        assert f"gh-rest: job={calls} " in result.stderr
