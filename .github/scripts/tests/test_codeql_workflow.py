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

WORKFLOW = Path(__file__).resolve().parents[2] / "workflows" / "codeql.yaml"


def uploads(name: str) -> list[dict[str, Any]]:
    steps = yaml.safe_load(WORKFLOW.read_text())["jobs"]["analyze"]["steps"]
    return [s for s in steps if s.get("uses", "").startswith(f"github/{name}@")]


class TestCodeQLWorkflow:
    def test_should_scan_a_pull_request_on_any_base_and_never_on_an_edit(self) -> None:
        """Should run on the default types with no base filter. A child needs its scan
        before GitHub moves it to main, and a run of an edit hides the required gate."""
        # YAML reads the on key as true.
        triggers = yaml.safe_load(WORKFLOW.read_text())[True]
        assert "pull_request" in triggers
        assert triggers["pull_request"] is None

    def test_should_not_poll_for_an_empty_analysis(self) -> None:
        """Should upload an empty analysis without polling its processing, since the
        gate waits for the analysis of each language."""
        (upload,) = uploads("codeql-action/upload-sarif")
        assert upload["if"] == "env.PLACEHOLDER == 'true'"
        assert upload["with"]["wait-for-processing"] is False

    def test_should_wait_for_a_real_analysis(self) -> None:
        """Should keep the wait on a real analysis, so a processing failure fails the
        job at once."""
        (analyze,) = uploads("codeql-action/analyze")
        assert "wait-for-processing" not in (analyze.get("with") or {})
