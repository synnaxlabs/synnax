#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Outages of the link between the Driver on the cRIO and the Core, made by a proxy on
this machine, while the Driver reads the NI 9205.

The cRIO dials the Core through a SeverableProxy on the address of this machine that it
reaches the Core on. The firewall of this machine must let the cRIO reach any port on
that address.
"""

import synnax as sy
from framework import wait
from framework.proxy import SeverableProxy
from tests.driver.ni_task import retrieve_present_device
from tests.driver.outage_case import Fault, eventually
from tests.driver.outage_counter import STATUS_TIMEOUT, WARM_UP_SAMPLES
from tests.hitl.crio_case import CRIO
from tests.hitl.crio_ni import CRIOAnalogRead
from tests.hitl.outage_case import (
    DRAIN_TIMEOUT,
    RemoteOutageCase,
    check_rate,
    read_times,
)

INDEX = "hitl_crio_ai_time"
"""The index of the channels of CRIOAnalogRead."""
RATE = CRIOAnalogRead.SAMPLE_RATE
FRAME = int(RATE / CRIOAnalogRead.STREAM_RATE)


class _ProxiedCRIO(CRIO):
    """The Driver on the cRIO, dialing the Core through the proxy of the case."""

    def core_address(self) -> tuple[str, int]:
        case = self._case
        assert isinstance(case, _CRIOOutageCase) and case.proxy is not None
        return case.proxy.listen_host, case.proxy.port


class _CRIOOutageCase(RemoteOutageCase[_ProxiedCRIO]):
    """Cuts the cRIO off from the Core while the Driver reads four inputs of the NI
    9205. Checks that the task runs on, that the Core gets all its samples less one gap
    at the start of the outage, and that the rack reports the outage."""

    machine = _ProxiedCRIO
    proxy: SeverableProxy | None = None

    def setup(self) -> None:
        conn = self.synnax_connection
        self.proxy = SeverableProxy(
            target_host=conn.server_address,
            target_port=conn.port,
            listen_host=conn.server_address,
        )
        super().setup()

    def run(self) -> None:
        devices = {"Mod1": retrieve_present_device(self.client, "Mod1")}
        channels = CRIOAnalogRead.create_channels(self.client, devices)
        task = sy.ni.AnalogReadTask(
            name="HITL cRIO Outage Read",
            sample_rate=RATE,
            stream_rate=CRIOAnalogRead.STREAM_RATE,
            channels=channels,
        )
        self.client.tasks.configure(task)
        started = sy.Timestamp.now()
        task.start()
        wait.samples(
            self.client, INDEX, WARM_UP_SAMPLES, since=started, timeout=STATUS_TIMEOUT
        )
        start = sy.Timestamp.now()

        outage = self.outage(since=started)
        wait.samples(self.client, INDEX, 1, since=outage.end, timeout=STATUS_TIMEOUT)
        self.check_running([task.key], outage)
        window = sy.TimeRange(start, sy.Timestamp.now())

        missing = 0

        def check() -> None:
            nonlocal missing
            times = read_times(self.client, INDEX, window)
            missing = check_rate(INDEX, times, rate=RATE, frame=FRAME, outage=outage)

        eventually(check, DRAIN_TIMEOUT)
        self.log(f"Samples missing at the outage start: {missing}")
        self.check_dropped(task.key, round(missing / FRAME))

    def teardown(self) -> None:
        try:
            super().teardown()
        finally:
            if self.proxy is not None:
                self.proxy.close()


class CRIOOutageReset(_CRIOOutageCase):
    """Drops each connection of the cRIO to the Core and refuses new ones."""

    fault = Fault.RESET

    def cut(self) -> None:
        assert self.proxy is not None
        self.proxy.sever()

    def join(self) -> None:
        if self.proxy is not None:
            self.proxy.restore()


class CRIOOutageStall(_CRIOOutageCase):
    """Forwards nothing between the cRIO and the Core, as a silent network loss does."""

    fault = Fault.STALL

    def cut(self) -> None:
        assert self.proxy is not None
        self.proxy.stall()

    def join(self) -> None:
        if self.proxy is not None:
            self.proxy.resume()
