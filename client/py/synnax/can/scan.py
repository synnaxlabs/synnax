#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from synnax.can.bus.types_gen import Adapter

SCAN_TYPE = "can_scan"
LIST_INTERFACES_COMMAND_TYPE = "list_interfaces"


class Interface(BaseModel):
    """A CAN interface that a Driver finds on its host."""

    adapter: Adapter
    """The adapter of a bus that opens the interface."""
    product: str | None = None
    """The product name of the adapter, such as its USB product string. It is None when
    the Driver finds none, as for a virtual interface."""
    serial: str | None = None
    """The serial number of the adapter. It is None when the Driver finds none."""
