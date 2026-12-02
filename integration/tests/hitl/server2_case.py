#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The Linux Driver, run on synnax-server-2 of the HITL station: a tower with a
real-time kernel and an Arduino Mega on USB."""

import pathlib

from framework import resources
from tests.hitl.linux_driver import LinuxDriver
from tests.hitl.remote_driver import RemoteDriverCase


class Server2(LinuxDriver):
    """The Linux Driver on server-2. Server-2 dials the Core over the office network."""

    host = "synnax@10.1.10.210"
    ssh_key = pathlib.Path("C:/hitl/keys/server2")
    rack_name = "synnax-server-2"
    resource = resources.SERVER_2
    # Serial ships dark, so a Driver runs it only when a flag names it.
    start_args = "--enable-integrations arc,serial"

    def prepare_binary(self) -> None:
        super().prepare_binary()
        # The udev rule of the Linux service gives its Driver /dev/cpu_dma_latency,
        # which keeps the cores out of deep idle at High.
        self.ssh(
            "sudo -n chgrp $(id -gn) /dev/cpu_dma_latency && "
            "sudo -n chmod 0660 /dev/cpu_dma_latency"
        )


class Server2Case(RemoteDriverCase[Server2]):
    """Runs the Driver of server-2 for the length of a test."""

    machine = Server2
