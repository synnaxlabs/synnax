#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""The Linux Driver, run on the Beckhoff CX5140 of the HITL station."""

import pathlib

from framework import resources
from tests.hitl.linux_driver import LinuxDriver
from tests.hitl.remote_driver import RemoteDriverCase


class CX(LinuxDriver):
    """The Linux Driver on the CX. It masters the EtherCAT bus on the enp1s0 port of the
    CX, and dials the Core over the office network."""

    host = "synnax@10.1.10.232"
    ssh_key = pathlib.Path("C:/hitl/keys/cx")
    rack_name = "synnax-cx-1"
    resource = resources.CX


class CXCase(RemoteDriverCase[CX]):
    """Runs the Driver of the CX for the length of a test."""

    machine = CX
