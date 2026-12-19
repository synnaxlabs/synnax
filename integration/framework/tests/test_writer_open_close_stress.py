#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any

import pytest

import synnax as sy
from framework.log_client import LogClient
from framework.models import STATUS
from tests.latency import writer_open_close_stress
from tests.latency.writer_open_close_stress import WriterOpenCloseStress


class Channels:
    def create(self, *, name: str, **_: Any) -> sy.Channel:
        return sy.Channel(name=name, data_type=sy.DataType.FLOAT32, virtual=True)


class Client:
    """A client whose channels exist and whose writers fail to open."""

    def __init__(self) -> None:
        self.channels = Channels()

    def open_writer(self, **_: Any) -> None:
        raise RuntimeError("writer failed")

    def close(self) -> None:
        pass


class Connection:
    """A connection whose clients fail to open after the first, when
    fail_after_first is set."""

    def __init__(self, *, fail_after_first: bool = False) -> None:
        self.fail_after_first = fail_after_first
        self.created = 0

    def create_client(self) -> Client:
        self.created += 1
        if self.fail_after_first and self.created > 1:
            raise RuntimeError("client failed")
        return Client()


class Case(WriterOpenCloseStress):
    """The case with no Core. It takes the fake as Any, since it is not a Synnax
    connection."""

    def __init__(self, connection: Any) -> None:
        self.name = "case"
        self._status = STATUS.INITIALIZING
        self._error_message = None
        self.metrics = {}
        self.log_client = LogClient(name=self.name)
        self.synnax_connection = connection
        self.client = connection.create_client()


class TestRun:
    def test_should_fail_when_a_writer_thread_fails(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(
            writer_open_close_stress, "TEST_DURATION", sy.TimeSpan.SECOND
        )
        with pytest.raises(RuntimeError, match="writer failed"):
            Case(Connection()).run()

    def test_should_fail_when_a_writer_thread_cannot_create_a_client(
        self, monkeypatch: pytest.MonkeyPatch
    ) -> None:
        monkeypatch.setattr(
            writer_open_close_stress, "TEST_DURATION", sy.TimeSpan.SECOND
        )
        with pytest.raises(RuntimeError, match="client failed"):
            Case(Connection(fail_after_first=True)).run()
