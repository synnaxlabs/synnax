#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from uuid import uuid4

import pytest
from pydantic import JsonValue

import synnax as sy
from framework.log_client import LogClient
from framework.models import STATUS
from framework.recorder import TaskStatus
from framework.streamer import Streamer
from framework.test_case import TestCase, param
from framework.tests.fake import Client
from synnax.status import SET_CHANNEL

WAIT = 5.0


class Case(TestCase):
    """A TestCase that needs no Core and records task statuses from task_status."""

    def __init__(self, task_status: TaskStatus | None) -> None:
        self.name = "case"
        self._status = STATUS.INITIALIZING
        self._error_message = None
        self.metrics = {}
        self.log_client = LogClient(name=self.name)
        self._task_status = task_status

    def run(self) -> None:
        pass


class TestParam:
    """Reads a test definition parameter with param."""

    def test_should_return_the_default_for_a_missing_key(self) -> None:
        assert param({}, "rate", 10) == 10

    def test_should_return_a_parameter_of_the_default_type(self) -> None:
        params: dict[str, JsonValue] = {"rate": 100, "mode": "a", "headed": True}
        assert param(params, "rate", 10) == 100
        assert param(params, "mode", "") == "a"
        assert param(params, "headed", False) is True

    def test_should_convert_an_int_for_a_float_default(self) -> None:
        value = param({"wait_time": 2}, "wait_time", 0.0)
        assert value == 2.0
        assert isinstance(value, float)

    @pytest.mark.parametrize(
        "read",
        [
            lambda: param({"key": "10"}, "key", 10),
            lambda: param({"key": 1.5}, "key", 10),
            lambda: param({"key": None}, "key", 0.0),
            lambda: param({"key": [1]}, "key", ""),
            lambda: param({"key": True}, "key", 101),
            lambda: param({"key": False}, "key", 0.0),
            lambda: param({"key": 1}, "key", False),
        ],
    )
    def test_should_reject_a_parameter_of_another_type(
        self, read: Callable[[], object]
    ) -> None:
        with pytest.raises(TypeError, match="Parameter 'key'"):
            read()


class TestShouldStop:
    """Reports that a case should stop once its manual timeout passes."""

    def test_should_stop_after_the_manual_timeout(self) -> None:
        case = Case(None)
        case.configure(loop_rate=0.001, manual_timeout=0.01)
        case.start_time = sy.Timestamp.now() - sy.TimeSpan.SECOND
        assert case.should_stop


class TestTaskStatus:
    """Reads the latest recorded status of a task with task_status."""

    def test_should_return_the_latest_status_of_the_task(self) -> None:
        key = uuid4()
        client = Client()
        with TaskStatus(client) as recorder:
            case = Case(recorder)
            assert case.task_status(key) is None
            raw = sy.task.Status(
                key="status",
                variant="info",
                message="Burn complete",
                time=sy.Timestamp.now(),
                owner=sy.task.resource_id(key),
                details=sy.task.StatusDetails(running=False),
            ).model_dump(mode="json")
            client.stream.push(sy.Frame({SET_CHANNEL: sy.Series([raw])}))
            assert recorder.wait_for(key, "Burn complete", timeout=WAIT)
            status = case.task_status(key)
        assert status is not None
        assert status.message == "Burn complete"
        assert status.details is not None
        assert not status.details.running

    def test_should_require_task_status_collection(self) -> None:
        with pytest.raises(RuntimeError, match="collect_task_status"):
            Case(None).task_status(uuid4())


class _Lifecycle(TestCase):
    """A TestCase that runs its lifecycle with no Core, and whose teardown raises
    teardown_error when set."""

    STATUS_SETTLE_DELAY = sy.TimeSpan(0)

    def __init__(self, teardown_error: Exception | None = None) -> None:
        self.name = "case"
        self._status = STATUS.INITIALIZING
        self._error_message = None
        self._error_traceback = None
        self.skip_reason = None
        self.metrics = {}
        self.log_client = LogClient(name=self.name)
        self._notifications = None
        self._task_status = None
        self._telemetry_writer = None
        self.streamer = Streamer(client=Client(), read_timeout=WAIT, log=self.log)
        self.is_running = False
        self.tlm = {}
        self._ch_uptime = "case_uptime"
        self._teardown_error = teardown_error

    def _start_client_threads(self) -> None:
        pass

    def run(self) -> None:
        pass

    def teardown(self) -> None:
        if self._teardown_error is not None:
            raise self._teardown_error


class TestExecute:
    """Runs the setup, run, and teardown of a case and sets its status."""

    def test_should_pass_a_case_whose_lifecycle_succeeds(self) -> None:
        case = _Lifecycle()
        case.execute()
        assert case.STATUS == STATUS.PASSED

    def test_should_fail_a_case_whose_teardown_raises(self) -> None:
        case = _Lifecycle(RuntimeError("could not delete the rack"))
        case.execute()
        assert case.STATUS == STATUS.FAILED
        assert case._error_message is not None
        assert "could not delete the rack" in case._error_message
