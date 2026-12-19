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

WORKFLOW = Path(__file__).resolve().parents[2] / "workflows" / "check.classify.yaml"


def step(job: str, name: str) -> dict[str, Any]:
    workflow = yaml.safe_load(WORKFLOW.read_text())
    steps: list[dict[str, Any]] = workflow["jobs"][job]["steps"]
    (found,) = [s for s in steps if s.get("name") == name]
    return found


class TestClassifyWorkflow:
    def test_should_keep_the_surface_folder_in_each_artifact(self) -> None:
        """Should root each artifact at out/, since upload-artifact roots a list of
        exact paths at their common folder and drops the surface-<name> folder."""
        paths = step("surface", "Upload the result")["with"]["path"].split()
        assert paths == ["out/*/status", "out/*/diff"]

    def test_should_merge_the_artifacts_into_one_folder(self) -> None:
        """Should merge the artifacts, since a single matched artifact extracts
        without a folder of its own and the folders come from the artifacts."""
        download = step("merge", "Download the results")["with"]
        assert download["merge-multiple"] is True
