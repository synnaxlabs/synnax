#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from synnax.can.bus.types_gen import Adapter, Backend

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


class ListFailure(BaseModel):
    """Why a backend of the Driver could not list one or more of its interfaces."""

    backend: Backend
    """The backend that failed."""
    message: str
    """What failed, and what to do about it."""


class Listing(BaseModel):
    """The CAN interfaces of the host of a Driver."""

    interfaces: list[Interface]
    """The interfaces found, in the order that the host gives them."""
    failures: list[ListFailure]
    """What interfaces can lack, and why. A backend that fails does not hide the
    interfaces of the others."""
