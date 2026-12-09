#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
from examples.simulators.device_sim import DeviceSim

import synnax as sy
from framework.log_client import LogClient
from framework.models import STATUS
from tests.driver.opcua_driver_responsiveness import OPCUADriverResponsiveness


class Sim(DeviceSim):
    """A simulator that starts and stops without a server."""

    host = "127.0.0.1"
    device_name = "fake"
    stopped = False

    def start(self) -> None:
        pass

    def stop(self, timeout: sy.TimeSpan = 5 * sy.TimeSpan.SECOND) -> None:
        self.stopped = True

    async def _run_server(self) -> None:
        pass


class Case(OPCUADriverResponsiveness):
    """The case with a simulator whose device cannot connect, and no Core."""

    def __init__(self) -> None:
        self.sim_classes = [Sim]
        self.name = "case"
        self._status = STATUS.INITIALIZING
        self._error_message = None
        self._error_traceback = None
        self.metrics = {}
        self.log_client = LogClient(name=self.name)
        self.sims = {}
        self._test_rack_keys = []
        self._test_device_keys = []
        self._test_task_keys = []
        self._test_icd_keys = []

    def _connect_device_for(self, sim_cls: type[DeviceSim]) -> None:
        raise RuntimeError("no device")


class TestTeardown:
    def test_should_stop_the_simulators_after_a_setup_that_failed(self) -> None:
        case = Case()
        with pytest.raises(RuntimeError, match="no device"):
            case.setup()
        sim = case.sims["fake"]
        assert isinstance(sim, Sim)
        case.teardown()
        assert sim.stopped
