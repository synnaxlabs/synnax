#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The Linux Driver, run on a Linux machine of the HITL station."""

import pathlib

from tests.hitl.remote_driver_case import RemoteDriverCase

_MAX_CLOCK_OFFSET_S = 0.01


class LinuxCase(RemoteDriverCase):
    """Runs the Linux Driver on a machine that syncs its clock to this one with chrony.
    The SSH user of the machine runs sudo with no password."""

    binary = pathlib.Path.home() / "synnax-binaries" / "synnax-driver-linux"

    def prepare_binary(self) -> None:
        # The capabilities that the Linux service gives the Driver: raw sockets for
        # EtherCAT, and a real-time thread with locked memory for its loop.
        self.ssh(
            "sudo -n setcap cap_net_raw,cap_sys_nice,cap_ipc_lock+ep "
            "$HOME/hitl/synnax-driver"
        )

    def check_clock(self) -> None:
        reply = self.ssh("chronyc -c tracking").strip()
        fields = reply.split(",")
        # Field 4 is the offset of the system clock in seconds, and the last is the leap
        # status.
        if (
            len(fields) < 14
            or fields[-1] != "Normal"
            or abs(float(fields[4])) > _MAX_CLOCK_OFFSET_S
        ):
            self.fail(
                f"The clock of {self.rack_name} is not in sync with chrony: {reply}"
            )
