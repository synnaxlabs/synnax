#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from freighter import UnaryClient
from synnax import rack, task
from synnax.serial.port.client import Client as PortClient
from synnax.serial.scan import (
    LIST_PORTS_COMMAND_TYPE,
    SCAN_TYPE,
    ListedPort,
    ListPortsReply,
)
from synnax.status import VARIANT_ERROR
from synnax.telem import CrudeTimeSpan


class Client:
    """Groups the clients of the serial resources."""

    ports: PortClient
    _tasks: task.Client

    def __init__(self, *, client: UnaryClient, tasks: task.Client) -> None:
        self.ports = PortClient(client=client)
        self._tasks = tasks

    def list_ports(
        self, rack: rack.Key, *, timeout: CrudeTimeSpan = 10
    ) -> list[ListedPort]:
        """Lists the serial ports that the Driver of a rack finds on its host. It opens
        no port, so it does not disturb a task that uses one.

        :param rack: The key of the rack.
        :param timeout: How long to wait for the Driver to answer, in seconds.
        :returns: The ports, sorted by path.
        :raises NotFoundError: If the rack has no serial scan task, as on a Driver that
            never had the serial integration on.
        :raises RuntimeError: If the Driver cannot list its ports, or stops before it
            answers.
        :raises TimeoutError: If the Driver does not answer within timeout.
        """
        scan = self._tasks.retrieve(type=SCAN_TYPE, rack=rack, one=True)
        status = scan.execute_command_sync(LIST_PORTS_COMMAND_TYPE, timeout=timeout)
        if status.variant == VARIANT_ERROR:
            raise RuntimeError(f"{status.message}: {status.description}")
        data = status.details.data if status.details is not None else None
        return ListPortsReply.model_validate(data).ports
