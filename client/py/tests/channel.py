#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import freighter
import synnax as sy
from synnax.channel.types_gen import New
from x.strings import random_name
from x.testutil import assert_eventually


def assert_eventually_channels_are_found(
    client: sy.Synnax, keys: list[sy.channel.Key]
) -> None:
    assert_eventually(lambda: client.channels.retrieve(keys))


def create_stored(client: sy.Synnax, data_type: sy.CrudeDataType) -> sy.Channel:
    """Creates a channel of data_type that stores its samples, with a random name."""
    return client.channels.create(name=random_name(), data_type=data_type)


def create_indexed(
    client: sy.Synnax,
    data_type: sy.CrudeDataType = sy.DataType.FLOAT64,
    *,
    name: str | None = None,
) -> tuple[sy.Channel, sy.Channel]:
    """Creates an index channel and a channel of data_type on it, as an older client
    made them. This client has no argument for either."""
    name = name or random_name()
    idx = _create(
        client,
        New(name=f"{name}_time", data_type=sy.DataType.TIMESTAMP, is_index=True),
    )
    return idx, create_on_index(client, idx, data_type, name=name)


def create_on_index(
    client: sy.Synnax,
    index: sy.Channel,
    data_type: sy.CrudeDataType = sy.DataType.FLOAT64,
    *,
    name: str | None = None,
) -> sy.Channel:
    """Creates a channel of data_type on index, as an older client made it."""
    return _create(
        client,
        New(
            name=name or random_name(),
            data_type=sy.DataType(data_type),
            index=index.key,
        ),
    )


def _create(client: sy.Synnax, channel: New) -> sy.Channel:
    (created,) = client.channels._creator.create([channel], False)
    return client.channels.retrieve(created.key)


class RetrieveCounter:
    """A middleware that counts the channel retrieve requests a client sends."""

    count: int

    def __init__(self) -> None:
        self.count = 0

    def __call__(
        self, ctx: freighter.Context, next: freighter.Next
    ) -> freighter.Context:
        # The HTTP transport puts the URL in protocol, so check both fields.
        if "/channel/retrieve" in ctx.target + ctx.protocol:
            self.count += 1
        return next(ctx)
