#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reads what an earlier scheduled nightly run left in an artifact."""

import io
import json
import subprocess
import zipfile
from collections.abc import Callable
from typing import Any

Api = Callable[..., bytes]

WORKFLOW = ".github/workflows/nightly.yaml"


def gh(*args: str) -> bytes:
    """Calls the GitHub API with the gh CLI."""
    return subprocess.run(["gh", "api", *args], capture_output=True, check=True).stdout


def trusted(run: dict[str, Any]) -> bool:
    """Returns True if run is a scheduled nightly run of this repository on main."""
    return bool(
        run["event"] == "schedule"
        and run["path"] == WORKFLOW
        and run["head_branch"] == "main"
        and run["head_repository"]["id"] == run["repository"]["id"]
    )


def last(
    api: Api, repo: str, run_id: int, name: str, file: str
) -> tuple[dict[str, Any], Any] | None:
    """Returns the newest scheduled nightly run before run_id that left the artifact
    called name, and the JSON of a file in that artifact."""
    found = [
        a
        for line in api(
            "--paginate",
            f"repos/{repo}/actions/artifacts?name={name}&per_page=100",
            "--jq",
            ".artifacts[] | tojson",
        ).splitlines()
        if not (a := json.loads(line))["expired"]
        and a["workflow_run"]["head_repository_id"]
        == a["workflow_run"]["repository_id"]
        and a["workflow_run"]["id"] < run_id
    ]
    for artifact in sorted(found, key=lambda a: a["workflow_run"]["id"], reverse=True):
        run = json.loads(
            api(f"repos/{repo}/actions/runs/{artifact['workflow_run']['id']}")
        )
        if not trusted(run):
            continue
        data = api(f"repos/{repo}/actions/artifacts/{artifact['id']}/zip")
        with zipfile.ZipFile(io.BytesIO(data)) as z:
            return run, json.loads(z.read(file))
    return None
