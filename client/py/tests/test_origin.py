#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest

import synnax as sy
from synnax.channel.types_gen import Origin
from x.strings import random_name


@pytest.mark.channel
class TestChannelOrigin:
    def test_create_and_retrieve_a_copy(self, client: sy.Synnax) -> None:
        origin = Origin(core=uuid4(), channel=7)
        ch = client.channels.create(
            sy.Channel(
                name=f"origin_{random_name()}",
                data_type=sy.DataType.FLOAT32,
                origin=origin,
            )
        )
        assert ch.origin == origin
        assert client.channels.retrieve(ch.key).origin == origin

    def test_default_to_no_origin(self) -> None:
        ch = sy.Channel(name="pt_02", data_type=sy.DataType.FLOAT32)
        assert ch.origin is None


@pytest.mark.ranger
class TestRangeOrigin:
    def test_create_and_retrieve_a_copy(self, client: sy.Synnax) -> None:
        core = uuid4()
        rng = client.ranges.create(
            sy.Range(
                name=f"origin_{random_name()}",
                time_range=sy.Timestamp.now().span_range(sy.TimeSpan.SECOND),
                origin=core,
            )
        )
        assert rng.origin == core
        assert client.ranges.retrieve(key=rng.key).origin == core
