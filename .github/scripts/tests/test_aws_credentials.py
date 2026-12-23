#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path
from typing import Any

import yaml

WORKFLOWS = Path(__file__).resolve().parents[2] / "workflows"
ACTION = "aws-actions/configure-aws-credentials@"


def steps() -> list[tuple[str, str, dict[str, Any]]]:
    return [
        (path.name, job, step)
        for path in sorted(WORKFLOWS.glob("*.yaml"))
        for job, spec in (yaml.safe_load(path.read_text()).get("jobs") or {}).items()
        for step in spec.get("steps") or []
        if step.get("uses", "").startswith(ACTION)
    ]


class TestAwsCredentials:
    def test_should_bound_each_request_for_a_role(self) -> None:
        """Should set a timeout on every step that assumes a role. Without one, the
        action never retries a stalled request, and the job runs until it times out."""
        found = steps()
        assert found
        unbounded = [
            f"{workflow} {job}"
            for workflow, job, step in found
            if not 0 < int(step["with"].get("aws-client-timeout-ms", 0)) <= 30_000
        ]
        assert unbounded == []
