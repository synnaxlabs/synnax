#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

import synnax as sy
from x.strings import random_name


def _create(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=f"dispatch_{random_name()}",
        data_type=sy.DataType.FLOAT32,
        virtual=True,
    )


@pytest.mark.channel
class TestChannelDispatch:
    def test_dispatch_several_actions(self, client: sy.Synnax) -> None:
        """Should apply a rename and a set in one dispatch."""
        ch = _create(client)
        name = f"dispatch_{random_name()}"
        client.channels.dispatch(
            ch.key,
            [
                sy.channel.rename(sy.channel.RenamePayload(name=name)),
                sy.channel.set(
                    sy.channel.SetPayload(path=["description"], value="Inlet")
                ),
            ],
        )
        got = client.channels.retrieve(ch.key)
        assert got.name == name
        assert got.description == "Inlet"

    def test_dispatch_one_action(self, client: sy.Synnax) -> None:
        """Should take a single action that is not in a list."""
        ch = _create(client)
        g = client.groups.create(f"dispatch_{random_name()}", scope="channel")
        client.channels.dispatch(
            ch.key,
            sy.channel.set(sy.channel.SetPayload(path=["group"], value=str(g.key))),
        )
        assert client.channels.retrieve(ch.key).group == g.key
        client.channels.dispatch(
            ch.key, sy.channel.remove(sy.channel.RemovePayload(key="group"))
        )
        assert client.channels.retrieve(ch.key).group is None

    def test_dispatch_refused(self, client: sy.Synnax) -> None:
        """Should apply no action when the Core refuses one of them."""
        ch = _create(client)
        with pytest.raises(
            sy.ValidationError, match=r"\[data_type\]: the path names no editable field"
        ):
            client.channels.dispatch(
                ch.key,
                [
                    sy.channel.set(
                        sy.channel.SetPayload(path=["description"], value="Inlet")
                    ),
                    sy.channel.set(sy.channel.SetPayload(path=["name"], value="b")),
                ],
            )
        assert client.channels.retrieve(ch.key).description == ""

    def test_dispatch_data_type(self, client: sy.Synnax) -> None:
        """Should change the data type of a channel through a set."""
        ch = _create(client)
        client.channels.dispatch(
            ch.key,
            sy.channel.set(sy.channel.SetPayload(path=["data_type"], value="float64")),
        )
        assert client.channels.retrieve(ch.key).data_type == sy.DataType.FLOAT64

    def test_dispatch_data_type_of_index(self, client: sy.Synnax) -> None:
        """Should refuse a change of the data type of an index channel."""
        index = client.channels.create(
            name=f"dispatch_{random_name()}",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        with pytest.raises(
            sy.ValidationError,
            match=f'cannot change the data type of index channel "{index.name}"',
        ):
            client.channels.dispatch(
                index.key,
                sy.channel.set(
                    sy.channel.SetPayload(path=["data_type"], value="int64")
                ),
            )
        assert client.channels.retrieve(index.key).data_type == sy.DataType.TIMESTAMP

    def test_dispatch_missing(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no channel has the key."""
        with pytest.raises(sy.NotFoundError):
            client.channels.dispatch(
                (1 << 31) - 1,
                sy.channel.rename(sy.channel.RenamePayload(name="missing")),
            )
