#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from freighter import UnaryClient
from synnax import rack, task
from synnax.can.bus.client import Client as BusClient
from synnax.can.scan import LIST_INTERFACES_COMMAND_TYPE, SCAN_TYPE, Interface
from synnax.status import VARIANT_ERROR
from synnax.telem import CrudeTimeSpan


class _ListInterfacesResult(BaseModel):
    interfaces: list[Interface]


class Client:
    """Groups the clients of the CAN resources."""

    buses: BusClient
    _tasks: task.Client

    def __init__(self, *, client: UnaryClient, tasks: task.Client) -> None:
        self.buses = BusClient(client=client)
        self._tasks = tasks

    def list_interfaces(
        self, rack: rack.Key, *, timeout: CrudeTimeSpan = 10
    ) -> list[Interface]:
        """Lists the CAN interfaces that the Driver of a rack finds on its host. It
        opens and changes no interface.

        :param rack: The key of the rack.
        :param timeout: How long to wait for the Driver to answer, in seconds.
        :returns: The interfaces in the order that the host gives them.
        :raises NotFoundError: If the rack has no CAN scan task, as on a Driver whose
            platform has no CAN backend.
        :raises RuntimeError: If the Driver fails to list the interfaces, or stops
            before it answers.
        :raises TimeoutError: If the Driver does not answer within timeout.
        """
        scan = self._tasks.retrieve(type=SCAN_TYPE, rack=rack, one=True)
        status = scan.execute_command_sync(
            LIST_INTERFACES_COMMAND_TYPE, timeout=timeout
        )
        if status.variant == VARIANT_ERROR:
            raise RuntimeError(f"{status.message}: {status.description}")
        data = status.details.data if status.details is not None else None
        return _ListInterfacesResult.model_validate(data).interfaces
