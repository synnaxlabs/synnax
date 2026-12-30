#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pathlib import Path

import yaml

WORKFLOW = Path(__file__).resolve().parents[2] / "workflows" / "label.yaml"


class TestLabelWorkflow:
    def test_should_read_the_config_of_the_default_branch(self) -> None:
        """The labeler reads its config from the merge commit when it finds no file."""
        steps = yaml.safe_load(WORKFLOW.read_text())["jobs"]["label"]["steps"]
        *checkouts, label = steps
        assert label["uses"].startswith("actions/labeler@")
        assert "configuration-path" not in label.get("with", {})
        assert checkouts
        for step in checkouts:
            assert step["uses"].startswith("actions/checkout@")
            assert step["with"]["ref"] == (
                "${{ github.event.repository.default_branch }}"
            )
            assert step["with"]["sparse-checkout"] == ".github"
