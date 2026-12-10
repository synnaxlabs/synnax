#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The Driver built for NI Linux Real-Time, run on the cRIO-9041 of the HITL station."""

import pathlib
import re

from framework import resources
from tests.hitl.remote_driver import RemoteDriver, RemoteDriverCase

_MAX_CLOCK_OFFSET_MS = 10


class CRIO(RemoteDriver):
    """The NI Linux Real-Time Driver on the cRIO. The cRIO syncs its clock to this
    machine over NTP, and dials the Core over the office network."""

    # On NI Linux Real-Time, admin is root.
    host = "admin@10.1.10.230"
    ssh_key = pathlib.Path("C:/hitl/keys/crio")
    binary = pathlib.Path.home() / "synnax-binaries" / "synnax-driver-nilinuxrt"
    rack_name = "synnax-crio-1"
    resource = resources.CRIO

    def check_clock(self) -> None:
        # ntpd can report a sync while its offset is far off.
        reply = self.ssh('ntpq -c "rv 0 leap,offset"')
        leap = re.search(r"leap=(\d+)", reply)
        offset = re.search(r"offset=([-+.\d]+)", reply)
        if (
            leap is None
            or offset is None
            or leap[1] != "00"
            or abs(float(offset[1])) > _MAX_CLOCK_OFFSET_MS
        ):
            raise RuntimeError(
                f"The cRIO's clock is not in sync over NTP: {reply.strip()}"
            )


class CRIOCase(RemoteDriverCase[CRIO]):
    """Runs the Driver of the cRIO for the length of a test."""

    machine = CRIO
