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

from review.post import GH, gh

BUDGET = 40
"""The most `gh` calls that one server makes. A tool makes one for each page."""
PAGES = 3
"""The most pages of 100 that `jobs` and `annotations` read."""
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
_SUITE = """query($id: ID!, $after: String) { node(id: $id) { ... on CheckSuite {
  checkRuns(first: 100, after: $after) { totalCount pageInfo { hasNextPage endCursor }
    nodes { databaseId name conclusion annotations(first: 20) {
      totalCount nodes { annotationLevel title message path } } } } } } }"""
_TRUNCATED = "A result with `truncated` true has only part of the `total` items."
TOOLS: list[dict[str, Any]] = [
    {
        "name": "runs",
        "description": f"Lists at most {RUNS} workflow runs, newest first. `created` "
        f"takes the GitHub search form, such as `>=2026-11-25`. {_TRUNCATED}",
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
        "description": f"Lists at most {PAGES * 100} jobs of a run, with the steps "
        f"that failed. {_TRUNCATED}",
        "inputSchema": {
            "type": "object",
            "properties": {"run": _ID},
            "required": ["run"],
        },
    },
    {
        "name": "annotations",
        "description": "Lists at most 20 annotations of each job of a run, for at "
        f"most {PAGES * 100} jobs. {_TRUNCATED}",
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
    record: Path | None = None
    """A file that holds the number of `gh` calls so far, for the launcher to log."""

    def _gh(self, *args: str) -> str:
        if self.calls >= BUDGET:
            raise Spent(f"all {BUDGET} calls of this session are spent")
        self.calls += 1
        if self.record is not None:
            self.record.write_text(str(self.calls))
        return self.gh(*args)

    def runs(
        self,
        workflow: str = "",
        branch: str = "",
        status: str = "",
        created: str = "",
        limit: int = 20,
    ) -> dict[str, Any]:
        if workflow and not _ARG.fullmatch(workflow):
            raise ValueError(f"workflow {workflow!r} is not a file name or an ID")
        if created and not _CREATED.fullmatch(created):
            raise ValueError(f"created {created!r} is not a date range")
        path = f"repos/{self.repo}/actions"
        path += f"/workflows/{workflow}/runs" if workflow else "/runs"
        query = {"branch": branch, "status": status, "created": created}
        fields = [a for k, v in query.items() if v for a in ("-f", f"{k}={v}")]
        jq = (
            "{total: .total_count, runs: [.workflow_runs[] | {id, workflow: .path,"
            " title: .display_title, branch: .head_branch, event, status, conclusion,"
            " created: .created_at, sha: .head_sha[0:10]}]}"
        )
        per = f"per_page={max(1, min(limit, RUNS))}"
        out = self._gh("api", "-X", "GET", path, "-F", per, *fields, "--jq", jq)
        page = json.loads(out)
        return _cut("runs", page["runs"], page["total"])

    def jobs(self, run: int) -> dict[str, Any]:
        jq = (
            "{total: .total_count, jobs: [.jobs[] | {id, name, conclusion, started:"
            " .started_at, completed: .completed_at, runner: .runner_name, failed:"
            ' [.steps[]? | select(.conclusion == "failure") | .name]}]}'
        )
        path = f"repos/{self.repo}/actions/runs/{int(run)}/jobs"
        found: list[Any] = []
        for n in range(1, PAGES + 1):
            args = ("-F", "per_page=100", "-F", f"page={n}", "--jq", jq)
            page = json.loads(self._gh("api", "-X", "GET", path, *args))
            found += page["jobs"]
            if not page["jobs"] or len(found) >= page["total"]:
                break
        return _cut("jobs", found, page["total"])

    def annotations(self, run: int) -> dict[str, Any]:
        path = f"repos/{self.repo}/actions/runs/{int(run)}"
        suite = self._gh("api", path, "--jq", ".check_suite_node_id").strip()
        jq = (
            ".data.node.checkRuns | {total: .totalCount, read: (.nodes | length),"
            " next: (if .pageInfo.hasNextPage then .pageInfo.endCursor else null end),"
            " jobs: [.nodes[] | .annotations as $a | select($a.totalCount > 0)"
            " | {job: .databaseId, name, conclusion, total: $a.totalCount,"
            " truncated: ($a.totalCount > ($a.nodes | length)),"
            " annotations: [$a.nodes[] | .message |= .[0:500]]}]}"
        )
        query = ("api", "graphql", "-f", f"query={_SUITE}", "-f", f"id={suite}")
        found: list[Any] = []
        read, after = 0, ""
        for _ in range(PAGES):
            cursor = ("-f", f"after={after}") if after else ()
            page = json.loads(self._gh(*query, *cursor, "--jq", jq))
            found += page["jobs"]
            read += page["read"]
            if not (after := page["next"]):
                break
        return {
            "total": page["total"],
            "truncated": read < page["total"],
            "jobs": found,
        }

    def log(self, job: int, pattern: str = "", tail: int = 20_000) -> str:
        path = f"repos/{self.repo}/actions/jobs/{int(job)}/logs"
        text = _ESCAPE.sub("", self._gh("api", "--allow-escape-sequences", path))
        if not pattern:
            data = text.encode()
            end = data[-max(1, min(tail, LOG_BYTES)) :]
            cut = f"Truncated: the last {len(end)} of {len(data)} bytes.\n"
            return (cut if len(end) < len(data) else "") + end.decode(errors="ignore")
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


def _cut(name: str, items: list[Any], total: int) -> dict[str, Any]:
    return {"total": total, "truncated": len(items) < total, name: items}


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


def config(path: Path, env: Mapping[str, str], record: Path) -> None:
    """Writes an MCP config for Claude Code that starts this server with the token and
    the repository in env. Only the server gets the token. The server writes the number
    of its `gh` calls to record."""
    scripts = Path(__file__).resolve().parents[1]
    server = {
        "command": sys.executable,
        "args": ["-m", "review.actions"],
        "env": {
            "GH_TOKEN": env["GH_TOKEN"],
            "GITHUB_REPOSITORY": env["GITHUB_REPOSITORY"],
            "ACTIONS_RECORD": str(record),
            "PATH": env["PATH"],
            "PYTHONPATH": os.pathsep.join(
                [str(scripts), str(scripts.parents[1] / "scripts")]
            ),
        },
    }
    path.write_text(json.dumps({"mcpServers": {"actions": server}}))


if __name__ == "__main__":
    record = os.environ.get("ACTIONS_RECORD")
    serve(
        Actions(
            repo=os.environ["GITHUB_REPOSITORY"],
            gh=gh,
            record=Path(record) if record else None,
        ),
        sys.stdin.buffer,
        sys.stdout,
    )
