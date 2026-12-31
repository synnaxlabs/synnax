#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

SCAN_TYPE = "serial_scan"
LIST_PORTS_COMMAND_TYPE = "list_ports"


class ListedPort(BaseModel):
    """A serial port that a Driver finds on its host."""

    path: str
    """The path that opens the port, such as COM3 or /dev/ttyUSB0."""
    description: str | None = None
    """What the host says the port is, such as its USB product string. It is None when
    the host gives none."""


class ListPortsReply(BaseModel):
    """The data of the reply to a list ports command."""

    ports: list[ListedPort]
