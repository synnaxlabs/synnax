#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from types import SimpleNamespace
from typing import Any

import synnax as sy
from framework.log_client import LogClient
from framework.models import STATUS
from tests.driver.task import WriteTaskCase


class Channels:
    """The channels of a Core that holds an index and a data channel for each of a
    command and a state."""

    def __init__(self) -> None:
        self.keys = {1: 0, 2: 1, 3: 0, 4: 3}
        """The index of each channel, or 0 for an index channel."""

    def retrieve(self, key: int) -> Any:
        if key not in self.keys:
            raise sy.NotFoundError(f"no channel {key}")
        index = self.keys[key]
        return SimpleNamespace(key=key, index=index or key, is_index=index == 0)

    def delete(self, keys: list[int]) -> None:
        for key in keys:
            del self.keys[key]


class Case(WriteTaskCase[Any]):
    """A write case after setup, with no Core."""

    task_name = "Write"

    def __init__(self, channels: Channels) -> None:
        self.name = "case"
        self._status = STATUS.RUNNING
        self._error_message = None
        self.log_client = LogClient(name=self.name)
        self.client: Any = SimpleNamespace(
            channels=channels, tasks=SimpleNamespace(delete=lambda key: None)
        )
        self.tsk = SimpleNamespace(key="task")

    def create_task(self) -> Any:
        raise NotImplementedError

    def _channel_keys(self, task: Any) -> list[int]:
        return [2]

    def _state_keys(self, task: Any) -> list[int]:
        return [4]


class TestTeardown:
    def test_should_delete_the_command_and_state_channels_and_indexes(self) -> None:
        channels = Channels()
        case = Case(channels)
        case.teardown()
        assert case._error_message is None
        assert channels.keys == {}
