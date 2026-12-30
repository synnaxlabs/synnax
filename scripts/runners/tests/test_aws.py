#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


import pytest

import aws
from aws import AWS

OLD = "ubuntu-build-bot-i-0f44"


def bot() -> dict:
    return {"state": "running", "tags": {"RunnerOS": "ubuntu"}}


class Fleet(AWS):
    """Stands in for AWS with two instances that the name OLD matches."""

    def __init__(self) -> None:
        self.found = {"i-0f44aa": bot(), "i-0f44bb": bot()}

    def instances(self) -> dict[str, dict]:
        return self.found


class TestInstance:
    """Tests for finding the instance that a command goes to."""

    def test_should_pass_over_an_instance_that_a_known_runner_claims(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(aws, "known_runners", lambda: {OLD, f"{OLD}bb"})
        assert Fleet().instance(OLD)[0] == "i-0f44aa"
        assert Fleet().instance(f"{OLD}bb")[0] == "i-0f44bb"

    def test_should_raise_when_two_instances_match(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(aws, "known_runners", lambda: {OLD})
        with pytest.raises(LookupError, match="2 EC2 instances match"):
            Fleet().instance(OLD)
