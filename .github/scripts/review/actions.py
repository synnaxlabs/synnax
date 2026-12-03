#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""An MCP server on stdio that lets Claude Code read the GitHub Actions runs of the
repository, so it can check claims about CI. It only reads.

    python3 -m review.actions

Environment: GH_TOKEN, a token with read scopes only, and GITHUB_REPOSITORY.
"""

import json
import os
import re
import subprocess
import sys
from collections.abc import Callable, Iterable, Mapping
from dataclasses import dataclass
from pathlib import Path
from typing import IO, Any

from review.post import GH, gh, json_lines

BUDGET = 40
"""The most `gh` calls that one server makes. A tool makes one or two."""
RUNS = 50
"""The most runs that `runs` returns."""
LOG_BYTES = 50_000
"""The most bytes of a log that `log` returns."""
MATCHES = 100
"""The most log lines that a pattern of `log` returns."""
LINE_CHARS = 400
_ARG = re.compile(r"[\w.-]+")
_ESCAPE = re.compile(r"\x1b\[[0-9;]*[A-Za-z]")
_CREATED = re.compile(r"[<>=]{0,2}[\dT:.Z-]+(?:\.\.[\dT:.Z-]+)?")
_ID = {"type": "integer", "minimum": 1}
_SUITE = """query($id: ID!) { node(id: $id) { ... on CheckSuite {
  checkRuns(first: 50) { nodes { databaseId name conclusion
    annotations(first: 20) { nodes { annotationLevel title message path } } } } } } }"""
TOOLS: list[dict[str, Any]] = [
    {
        "name": "runs",
        "description": f"Lists at most {RUNS} workflow runs, newest first. `created` "
        "takes the GitHub search form, such as `>=2026-11-25`.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "workflow": {"type": "string", "description": "File name or ID"},
                "branch": {"type": "string"},
                "status": {"type": "string", "description": "Such as `failure`"},
                "created": {"type": "string"},
                "limit": {"type": "integer", "minimum": 1, "maximum": RUNS},
            },
        },
    },
    {
        "name": "jobs",
        "description": "Lists the jobs of a run, with the steps that failed.",
        "inputSchema": {
            "type": "object",
            "properties": {"run": _ID},
            "required": ["run"],
        },
    },
    {
        "name": "annotations",
        "description": "Lists the error and warning annotations of each job of a run.",
        "inputSchema": {
            "type": "object",
            "properties": {"run": _ID},
            "required": ["run"],
        },
    },
    {
        "name": "log",
        "description": f"Returns the lines of a job log that match the regular "
        f"expression `pattern`, at most {MATCHES}, or else the last `tail` bytes of "
        f"the log, at most {LOG_BYTES}.",
        "inputSchema": {
            "type": "object",
            "properties": {
                "job": _ID,
                "pattern": {"type": "string"},
                "tail": {"type": "integer", "minimum": 1, "maximum": LOG_BYTES},
            },
            "required": ["job"],
        },
    },
]


class Spent(RuntimeError):
    """The server made all the `gh` calls of its budget."""


@dataclass(kw_only=True)
class Actions:
    """The tools of the server, for one repository."""

    repo: str
    gh: GH
    calls: int = 0

    def _gh(self, *args: str) -> str:
        if self.calls >= BUDGET:
            raise Spent(f"all {BUDGET} calls of this session are spent")
        self.calls += 1
        return self.gh(*args)

    def runs(
        self,
        workflow: str = "",
        branch: str = "",
        status: str = "",
        created: str = "",
        limit: int = 20,
    ) -> list[Any]:
        if workflow and not _ARG.fullmatch(workflow):
            raise ValueError(f"workflow {workflow!r} is not a file name or an ID")
        if created and not _CREATED.fullmatch(created):
            raise ValueError(f"created {created!r} is not a date range")
        path = f"repos/{self.repo}/actions"
        path += f"/workflows/{workflow}/runs" if workflow else "/runs"
        query = {"branch": branch, "status": status, "created": created}
        fields = [a for k, v in query.items() if v for a in ("-f", f"{k}={v}")]
        jq = (
            ".workflow_runs[] | {id, workflow: .path, title: .display_title,"
            " branch: .head_branch, event, status, conclusion, created: .created_at,"
            " sha: .head_sha[0:10]}"
        )
        per = f"per_page={max(1, min(limit, RUNS))}"
        return json_lines(
            self._gh("api", "-X", "GET", path, "-F", per, *fields, "--jq", jq)
        )

    def jobs(self, run: int) -> list[Any]:
        jq = (
            ".jobs[] | {id, name, conclusion, started: .started_at, completed:"
            " .completed_at, runner: .runner_name, failed: [.steps[]?"
            ' | select(.conclusion == "failure") | .name]}'
        )
        path = f"repos/{self.repo}/actions/runs/{int(run)}/jobs"
        return json_lines(
            self._gh("api", "-X", "GET", path, "-F", "per_page=100", "--jq", jq)
        )

    def annotations(self, run: int) -> list[Any]:
        path = f"repos/{self.repo}/actions/runs/{int(run)}"
        suite = self._gh("api", path, "--jq", ".check_suite_node_id").strip()
        jq = (
            ".data.node.checkRuns.nodes[] | {job: .databaseId, name, conclusion,"
            " annotations: [.annotations.nodes[] | .message |= .[0:500]]}"
            " | select(.annotations != [])"
        )
        query = f"query={_SUITE}"
        return json_lines(
            self._gh("api", "graphql", "-f", query, "-f", f"id={suite}", "--jq", jq)
        )

    def log(self, job: int, pattern: str = "", tail: int = 20_000) -> str:
        path = f"repos/{self.repo}/actions/jobs/{int(job)}/logs"
        text = _ESCAPE.sub("", self._gh("api", "--allow-escape-sequences", path))
        if not pattern:
            end = text.encode()[-max(1, min(tail, LOG_BYTES)) :]
            return end.decode(errors="ignore")
        try:
            rx = re.compile(pattern)
        except re.error as e:
            raise ValueError(f"pattern {pattern!r}: {e}") from e
        found = [
            f"{n}: {line[:LINE_CHARS]}"
            for n, line in enumerate(text.split("\n"), 1)
            if rx.search(line)
        ]
        more = len(found) - MATCHES
        return "\n".join(
            found[:MATCHES] + ([f"{more} more lines match."] if more > 0 else [])
        )


def handle(actions: Actions, message: Mapping[str, Any]) -> dict[str, Any] | None:
    """Answers one JSON-RPC message of MCP. Returns None for a notification."""
    if "id" not in message:
        return None
    method, params = message.get("method"), message.get("params") or {}
    if method == "initialize":
        result: dict[str, Any] = {
            "protocolVersion": params.get("protocolVersion", "2025-06-18"),
            "capabilities": {"tools": {}},
            "serverInfo": {"name": "actions", "version": "1"},
        }
    elif method == "ping":
        result = {}
    elif method == "tools/list":
        result = {"tools": TOOLS}
    elif method == "tools/call":
        result = _call(actions, params.get("name", ""), params.get("arguments") or {})
    else:
        error = {"code": -32601, "message": f"unknown method {method!r}"}
        return {"jsonrpc": "2.0", "id": message["id"], "error": error}
    return {"jsonrpc": "2.0", "id": message["id"], "result": result}


def _call(actions: Actions, name: str, args: dict[str, Any]) -> dict[str, Any]:
    tools: dict[str, Callable[..., Any]] = {
        "runs": actions.runs,
        "jobs": actions.jobs,
        "annotations": actions.annotations,
        "log": actions.log,
    }
    try:
        if name not in tools:
            raise ValueError(f"unknown tool {name!r}")
        out = tools[name](**args)
        text = out if isinstance(out, str) else json.dumps(out)
        return {"content": [{"type": "text", "text": text}], "isError": False}
    except (ValueError, TypeError, Spent, subprocess.CalledProcessError) as e:
        return {"content": [{"type": "text", "text": str(e)}], "isError": True}


def serve(actions: Actions, lines: Iterable[bytes], out: IO[str]) -> None:
    for line in lines:
        if not line.strip():
            continue
        if (reply := handle(actions, json.loads(line))) is not None:
            out.write(json.dumps(reply) + "\n")
            out.flush()


def config(path: Path, env: Mapping[str, str]) -> None:
    """Writes an MCP config for Claude Code that starts this server with the token and
    the repository in env. Only the server gets the token."""
    scripts = Path(__file__).resolve().parents[1]
    server = {
        "command": sys.executable,
        "args": ["-m", "review.actions"],
        "env": {
            "GH_TOKEN": env["GH_TOKEN"],
            "GITHUB_REPOSITORY": env["GITHUB_REPOSITORY"],
            "PATH": env["PATH"],
            "PYTHONPATH": os.pathsep.join(
                [str(scripts), str(scripts.parents[1] / "scripts")]
            ),
        },
    }
    path.write_text(json.dumps({"mcpServers": {"actions": server}}))


if __name__ == "__main__":
    serve(
        Actions(repo=os.environ["GITHUB_REPOSITORY"], gh=gh),
        sys.stdin.buffer,
        sys.stdout,
    )
