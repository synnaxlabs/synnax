#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The hardware of the HITL station and the hitl cases that need it.

Run as a module before the hitl suites. It waits until the embedded Driver reports each
device and each machine accepts a connection, then prints one line for each missing
piece of hardware. In GitHub Actions, it also writes the lines to the job summary and
sets the output `exclude` to the cases that need missing hardware, for `tc -x`.
"""

import argparse
import os
import socket
import sys
import time
from collections.abc import Callable, Sequence
from dataclasses import dataclass

import synnax as sy
from tests.driver.ni_task import retrieve_present_device
from tests.hitl import ethercat, modbus_relay, ni_cdaq, ni_usb6000
from tests.hitl.crio_case import CRIO
from tests.hitl.cx_case import CX
from tests.hitl.labjack import T4_SERIAL, retrieve_labjack
from tests.hitl.server2_case import Server2

TIMEOUT = 3 * sy.TimeSpan.MINUTE
"""How long the check waits for all the hardware. The first scans of the Driver come
some seconds after it starts."""
_MIN_TIMEOUT = 10 * sy.TimeSpan.SECOND
"""How long the check waits for each piece of hardware after TIMEOUT runs out. NI scans
every 5 seconds."""
_SSH_PORT = 22


@dataclass(frozen=True)
class Hardware:
    """A piece of hardware of the station."""

    name: str
    """How the tests find it, such as an NI MAX alias or an address."""
    kind: str
    """What the hardware is, such as `NI 9375 in the cDAQ-9185`."""
    cases: tuple[str, ...]
    """The hitl cases that fail without it."""
    find: Callable[[sy.TimeSpan], object]
    """Returns once the hardware is present. Raises TimeoutError or OSError when the
    hardware is not present within the time span."""

    def missing_line(self) -> str:
        return f"Missing {self.kind} at {self.name}. Skipped: {', '.join(self.cases)}"


def _reachable(host: str, port: int) -> Callable[[sy.TimeSpan], object]:
    def connect(timeout: sy.TimeSpan) -> None:
        def accepted() -> bool | None:
            try:
                with socket.create_connection((host, port), timeout=5):
                    return True
            except OSError:
                return None

        if sy.poll(accepted, timeout=timeout, interval=1) is None:
            raise TimeoutError(f"{host}:{port} does not accept connections")

    return connect


def _address(ssh_host: str) -> str:
    return ssh_host.rpartition("@")[2]


def _ethercat_bus(client: sy.Synnax, timeout: sy.TimeSpan) -> object:
    return ethercat.wait_for_slaves(
        client,
        client.racks.retrieve_embedded_rack().key,
        dict(enumerate(ethercat.SLAVES, 1)),
        timeout=timeout,
    )


def hardware(client: sy.Synnax) -> list[Hardware]:
    """Returns the hardware that the hitl suites need. The cRIO, the CX, and server-2
    count as present when they accept SSH. Their own devices show only once a test
    starts their Drivers."""
    return [
        Hardware(
            name=ni_cdaq.LOCATION,
            kind="NI 9375 in the cDAQ-9185",
            cases=("hitl/ni_cdaq", "hitl/ni_cdaq_perf"),
            find=lambda t: retrieve_present_device(client, ni_cdaq.LOCATION, timeout=t),
        ),
        Hardware(
            name=ni_usb6000.LOCATION,
            kind="NI USB-6000",
            cases=("hitl/ni_usb6000", "hitl/server1_arc", "hitl/fan_out"),
            find=lambda t: retrieve_present_device(
                client, ni_usb6000.LOCATION, timeout=t
            ),
        ),
        Hardware(
            name=T4_SERIAL,
            kind="LabJack T4",
            cases=("hitl/labjack", "hitl/labjack_perf", "hitl/server1_arc"),
            find=lambda t: retrieve_labjack(client, T4_SERIAL, timeout=t),
        ),
        Hardware(
            name="the embedded rack",
            kind="EtherCAT bus",
            cases=(
                "hitl/ethercat",
                "hitl/ethercat_settings",
                "hitl/ethercat_commands",
                "hitl/ethercat_arc",
                "hitl/ethercat_startup",
                "hitl/ethercat_scan",
                "hitl/ethercat_frames",
                "hitl/ethercat_restarts",
                "hitl/ethercat_perf",
            ),
            find=lambda t: _ethercat_bus(client, t),
        ),
        Hardware(
            name=f"{modbus_relay.HOST}:{modbus_relay.PORT}",
            kind="Modbus relay",
            cases=("hitl/modbus_relay",),
            find=_reachable(modbus_relay.HOST, modbus_relay.PORT),
        ),
        Hardware(
            name=_address(CRIO.host),
            kind="cRIO-9041",
            cases=(
                "hitl/crio_driver",
                "hitl/crio_ni",
                "hitl/crio_arc",
                "hitl/crio_service",
                "hitl/crio_perf",
                "hitl/fan_out",
            ),
            find=_reachable(_address(CRIO.host), _SSH_PORT),
        ),
        Hardware(
            name=_address(CX.host),
            kind="Beckhoff CX5140",
            cases=("hitl/cx_driver", "hitl/cx_ethercat", "hitl/cx_arc", "hitl/fan_out"),
            find=_reachable(_address(CX.host), _SSH_PORT),
        ),
        Hardware(
            name=_address(Server2.host),
            kind="synnax-server-2",
            cases=(
                "hitl/server2_driver",
                "hitl/server2_service",
                "hitl/server2_network",
                "hitl/server2_labjack",
                "hitl/server2_arc",
                "hitl/server2_labjack_perf",
                "hitl/arc_timing",
                "hitl/cx_arc",
                "hitl/fan_out",
            ),
            find=_reachable(_address(Server2.host), _SSH_PORT),
        ),
    ]


def find_missing(
    hardware: Sequence[Hardware],
    *,
    timeout: sy.CrudeTimeSpan = TIMEOUT,
) -> list[Hardware]:
    """Returns the hardware that is not present within timeout. Hardware checked after
    the timeout runs out still gets a short wait of its own."""
    deadline = time.monotonic() + sy.TimeSpan.from_seconds(timeout).seconds
    missing: list[Hardware] = []
    for hw in hardware:
        left = sy.TimeSpan.from_seconds(max(deadline - time.monotonic(), 0))
        try:
            hw.find(max(left, _MIN_TIMEOUT))
        except (TimeoutError, OSError):
            missing.append(hw)
    return missing


def excluded_cases(missing: Sequence[Hardware]) -> list[str]:
    """Returns each case that needs a piece of missing hardware, once."""
    return list(dict.fromkeys(case for hw in missing for case in hw.cases))


def _append(path: str | None, text: str) -> None:
    if path:
        with open(path, "a", encoding="utf-8") as f:
            f.write(text)


def report(missing: Sequence[Hardware]) -> None:
    """Prints a line for each piece of missing hardware. In GitHub Actions, also writes
    the lines to the job summary and sets the outputs `exclude` and `missing`."""
    for hw in missing:
        print(f"::error title=Missing HITL hardware::{hw.missing_line()}")
    if not missing:
        print("All the hardware of the HITL station is present.")
    _append(
        os.environ.get("GITHUB_OUTPUT"),
        f"exclude={','.join(excluded_cases(missing))}\nmissing={len(missing)}\n",
    )
    if missing:
        lines = "".join(f"- {hw.missing_line()}\n" for hw in missing)
        _append(
            os.environ.get("GITHUB_STEP_SUMMARY"),
            f"## Missing HITL hardware\n\n{lines}\n",
        )


def main(argv: Sequence[str] | None = None) -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--server", default="localhost")
    parser.add_argument("--port", type=int, default=9090)
    parser.add_argument("--username", default="synnax")
    parser.add_argument("--password", default="seldon")
    args = parser.parse_args(argv)
    client = sy.Synnax(
        host=args.server,
        port=args.port,
        username=args.username,
        password=args.password,
    )
    report(find_missing(hardware(client)))
    sys.stdout.flush()


if __name__ == "__main__":
    main()
