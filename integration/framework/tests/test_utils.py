#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from pathlib import Path
from typing import Any

import pytest
from pydantic import ValidationError

import synnax as sy
from framework import utils


class TestReadJSONObject:
    def test_should_read_a_nested_object(self, tmp_path: Path) -> None:
        path = tmp_path / "export.json"
        path.write_text('{"type": "lineplot", "channels": {"y1": [1, 2]}}')
        assert utils.read_json_object(str(path)) == {
            "type": "lineplot",
            "channels": {"y1": [1, 2]},
        }

    @pytest.mark.parametrize("content", ["[1, 2]", '"text"', "3", "null"])
    def test_should_reject_json_that_is_not_an_object(
        self, tmp_path: Path, content: str
    ) -> None:
        path = tmp_path / "export.json"
        path.write_text(content)
        with pytest.raises(ValidationError, match="Input should be an object"):
            utils.read_json_object(str(path))


class TestHold:
    @pytest.mark.parametrize("reason", ["", "  "])
    def test_should_reject_a_blank_reason(self, reason: str) -> None:
        with pytest.raises(ValueError, match="needs a reason"):
            utils.hold(0, reason=reason)

    def test_should_block_for_the_duration(self) -> None:
        timer = sy.Timer()
        utils.hold(0.05, reason="measures the block")
        assert timer.elapsed() >= 50 * sy.TimeSpan.MILLISECOND


class _Client(sy.Synnax):
    """A client whose latest read is empty and whose recent read holds value."""

    def __init__(self, value: float) -> None:
        self.value = value

    def read_latest(self, *_: Any, **__: Any) -> Any:
        return sy.Series([], data_type=sy.DataType.FLOAT64)

    def read(self, *_: Any, **__: Any) -> Any:
        return sy.Series([self.value])


class TestReadLatestValue:
    def test_should_fall_back_to_a_recent_read(self) -> None:
        assert utils.read_latest_value(_Client(1.5), "ch") == 1.5


class TestEscapeRoleName:
    @pytest.mark.parametrize("text", ["Radians/s", "in/s", "Volts", "a.b (c)"])
    def test_should_match_the_text_exactly(self, text: str) -> None:
        assert re.fullmatch(utils.escape_role_name(text), text) is not None

    def test_should_escape_every_slash(self) -> None:
        assert re.search(r"(?<!\\)/", utils.escape_role_name("a/b/c")) is None
