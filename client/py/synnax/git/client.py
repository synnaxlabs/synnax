#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from freighter import UnaryClient
from synnax.git import remote, unit


class Client:
    """The clients of the Git resources in a Core."""

    remotes: remote.Client
    """Connects the Core to the Git repository of its configuration."""
    units: unit.Client
    """Tells how far each project, and the Global tier, is behind Git."""

    def __init__(self, *, client: UnaryClient) -> None:
        self.remotes = remote.Client(client=client)
        self.units = unit.Client(client=client)
