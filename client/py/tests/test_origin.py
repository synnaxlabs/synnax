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
from synnax.channel import Origin
from synnax.channel.payload import Payload
from x.strings import random_name


@pytest.mark.channel
class TestChannelOrigin:
    def test_create_leaves_out_the_origin(self, client: sy.Synnax) -> None:
        """Should create a channel copied from another Core as one of this Core."""
        copy = sy.Channel.model_validate(
            Payload(
                name=f"origin_{random_name()}",
                data_type=sy.DataType.FLOAT32,
                origin=Origin(core=uuid4(), channel=7),
            ),
            from_attributes=True,
        )
        ch = client.channels.create(copy)
        assert ch.origin is None
        assert client.channels.retrieve(ch.key).origin is None

    def test_retrieve_the_copies_of_a_core_without_copies(
        self, client: sy.Synnax
    ) -> None:
        client.channels.create(
            name=f"origin_{random_name()}", data_type=sy.DataType.FLOAT32
        )
        assert client.channels.retrieve(origin_core=uuid4()) == []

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
        assert [r.key for r in client.ranges.retrieve(origin_core=core)] == [rng.key]
