#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from freighter import UnaryClient
from synnax.ethercat import master, slave


class Client:
    """The clients of the EtherCAT resources in a Core."""

    masters: master.Client
    """Creates, retrieves, and deletes EtherCAT masters."""
    slaves: slave.Client
    """Creates, retrieves, and deletes EtherCAT slaves."""

    def __init__(self, *, client: UnaryClient) -> None:
        self.masters = master.Client(client=client)
        self.slaves = slave.Client(client=client)
