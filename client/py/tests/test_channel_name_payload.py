#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any

import pytest

import synnax as sy
from synnax.channel.client import Channel, Client
from synnax.channel.payload import Payload


class _Creator:
    """Records the payloads that a create sends and returns them as the Core would."""

    def __init__(self) -> None:
        self.sent: list[Payload] = []

    def create(
        self, channels: list[Payload], retrieve_if_exists: bool
    ) -> list[Payload]:
        self.sent = channels
        return [c.model_copy(update={"key": i + 1}) for i, c in enumerate(channels)]


def _client(creator: _Creator) -> Client:
    none: Any = None
    writer: Any = creator
    return Client(client=none, frame_client=none, retriever=none, creator=writer)


@pytest.mark.channel
class TestChannelNamePayload:
    def test_to_payload_keeps_the_handle_and_the_texts(self) -> None:
        ch = Channel(
            handle="pt_01",
            name="Inlet pressure",
            description="Upstream of the filter",
            data_type=sy.DataType.FLOAT32,
        )
        assert ch.to_payload().handle == "pt_01"
        assert ch.to_payload().name == "Inlet pressure"
        assert ch.to_payload().description == "Upstream of the filter"

    def test_create_of_a_channel_sends_them(self) -> None:
        creator = _Creator()
        created = _client(creator).create(
            Channel(
                handle="pt_02",
                name="Inlet pressure",
                description="Upstream of the filter",
                data_type=sy.DataType.FLOAT32,
                virtual=True,
            )
        )
        assert creator.sent[0].handle == "pt_02"
        assert creator.sent[0].name == "Inlet pressure"
        assert creator.sent[0].description == "Upstream of the filter"
        assert created.name == "Inlet pressure"

    def test_create_by_name_leaves_the_handle_to_the_core(self) -> None:
        creator = _Creator()
        create: Any = _client(creator).create
        create(name="PT 03", data_type=sy.DataType.FLOAT32, virtual=True)
        assert creator.sent[0].handle == ""
        assert creator.sent[0].name == "PT 03"

    def test_refuse_an_invalid_handle(self) -> None:
        with pytest.raises(ValueError, match="should match pattern"):
            Channel(handle="PT 04", data_type=sy.DataType.FLOAT32)

    @pytest.mark.parametrize("field", ["name", "description"])
    def test_cap_counts_code_points_as_the_core_does(self, field: str) -> None:
        make: Any = Channel
        make(**{field: "\U0001f600" * 1024}, data_type=sy.DataType.FLOAT32)
        with pytest.raises(ValueError, match="at most 1024 characters"):
            make(**{field: "\U0001f600" * 1025}, data_type=sy.DataType.FLOAT32)
