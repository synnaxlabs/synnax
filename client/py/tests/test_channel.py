#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from concurrent.futures import ThreadPoolExecutor
from uuid import uuid4

import numpy as np
import pydantic
import pytest

import synnax as sy
from freighter.mock import MockUnaryClient
from synnax import schematic
from synnax.channel.types_gen import RetrieveRequest, RetrieveResponse
from tests.conftest import HOST, PORT
from tests.user import create_user
from x import control, filter, net, spatial
from x.strings import random_name
from x.telem import seconds_linspace
from x.testutil import assert_eventually, untyped


def channel_name() -> str:
    return f"test_{random_name()}"


@pytest.mark.channel
class TestChannel:
    """Tests all things related to channel operations. Create, delete, retrieve, etc."""

    def test_create_index(self, client: sy.Synnax) -> None:
        """Should create an index channel."""
        name = channel_name()
        channel = client.channels.create(
            name=name, data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        assert channel.name == name
        assert channel.key != 0
        assert channel.data_type == sy.DataType.TIMESTAMP
        assert channel.is_index is True
        assert channel.index == channel.key

    def test_create_index_channel_bad_data_type(self, client: sy.Synnax) -> None:
        """Should raise a validation error when creating an index channel with a bad
        data type
        """
        with pytest.raises(sy.ValidationError):
            client.channels.create(
                name=channel_name(), data_type=sy.DataType.FLOAT64, is_index=True
            )

    def test_create_index_no_data_type_provided(self, client: sy.Synnax) -> None:
        """Should infer the data type as Timestamp when creating an index channel
        without a data type
        """
        ch = client.channels.create(name=channel_name(), is_index=True)
        assert ch.data_type == sy.DataType.TIMESTAMP

    def test_create_index_no_name_provided(self, client: sy.Synnax) -> None:
        """Should raise a validation error when creating an index channel without a
        name
        """
        with pytest.raises(pydantic.ValidationError):
            client.channels.create(data_type=sy.DataType.TIMESTAMP, is_index=True)

    def test_create_indexed_pair(self, client: sy.Synnax) -> None:
        """Should create a channel with an index channel"""
        idx = client.channels.create(
            name=channel_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        data_name = channel_name()
        data = client.channels.create(
            name=data_name, data_type=sy.DataType.FLOAT64, index=idx.key
        )
        assert data.name == data_name
        assert data.key != 0
        assert data.data_type == sy.DataType.FLOAT64
        assert data.is_index is False
        assert data.index == idx.key

    def test_create_nonexistent_index(self, client: sy.Synnax) -> None:
        """Should raise a validation error when creating a channel with a non-existent
        index
        """
        with pytest.raises(sy.ValidationError):
            client.channels.create(
                name=channel_name(), data_type=sy.DataType.FLOAT64, index=12345678
            )

    def test_create_indexed_pair_no_name(self, client: sy.Synnax) -> None:
        """Should raise a validation error when creating a data channel with no name"""
        idx = client.channels.create(
            name=channel_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        with pytest.raises(pydantic.ValidationError):
            client.channels.create(data_type=sy.DataType.FLOAT64, index=idx.key)

    def test_create_indexed_pair_no_data_type(self, client: sy.Synnax) -> None:
        """Should raise a validation error when creating an index channel with no data
        type
        """
        idx = client.channels.create(
            name=channel_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        with pytest.raises(sy.ValidationError, match="needs a data type"):
            client.channels.create(name=channel_name(), index=idx.key)

    def test_create_from_list(self, client: sy.Synnax) -> None:
        """Should create a list of valid channels"""
        ch_one = sy.Channel(
            name="test" + channel_name(),
            is_index=True,
            data_type=sy.DataType.TIMESTAMP,
        )
        ch_two = sy.Channel(
            name="test" + channel_name(),
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        channels = client.channels.create([ch_one, ch_two])
        assert len(channels) == 2
        for channel in channels:
            assert channel.name.startswith("test")
            assert channel.key != 0

    def test_create_from_single_instance(self, client: sy.Synnax) -> None:
        """Should create a single channel from a channel instance"""
        name = channel_name()
        channel = sy.Channel(
            name=name,
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
        )
        channel = client.channels.create(channel)
        assert channel.name == name
        assert channel.key != 0
        assert channel.data_type == sy.DataType.TIMESTAMP
        assert channel.is_index is True
        assert channel.index == channel.key

    def test_create_retrieve_if_name_exists(self, client: sy.Synnax) -> None:
        """Should return the existing channel and create no duplicate"""
        name = channel_name()
        ch = client.channels.create(
            name=name, virtual=True, data_type=sy.DataType.FLOAT32
        )
        again = client.channels.create(
            name=name,
            virtual=True,
            data_type=sy.DataType.FLOAT32,
            retrieve_if_name_exists=True,
        )
        assert again.key == ch.key
        assert [c.key for c in client.channels.retrieve([name])] == [ch.key]

    def test_create_retrieve_if_name_exists_concurrent(self, client: sy.Synnax) -> None:
        """Should create one channel when creates of the same name run at once"""
        name = channel_name()

        def create(_: int) -> sy.Channel:
            return client.channels.create(
                name=name,
                virtual=True,
                data_type=sy.DataType.FLOAT32,
                retrieve_if_name_exists=True,
            )

        with ThreadPoolExecutor(max_workers=10) as pool:
            keys = {ch.key for ch in pool.map(create, range(10))}
        assert len(keys) == 1
        assert {c.key for c in client.channels.retrieve([name])} == keys

    def test_create_retrieve_if_name_exists_keeps_order(
        self, client: sy.Synnax
    ) -> None:
        """Should return the channels in the order they were passed"""
        name = channel_name()
        ch = client.channels.create(
            name=name, virtual=True, data_type=sy.DataType.FLOAT32
        )
        new_name = channel_name()
        created = client.channels.create(
            [
                sy.Channel(name=new_name, virtual=True, data_type=sy.DataType.FLOAT32),
                sy.Channel(name=name, virtual=True, data_type=sy.DataType.FLOAT32),
            ],
            retrieve_if_name_exists=True,
        )
        assert [c.name for c in created] == [new_name, name]
        assert created[1].key == ch.key

    def test_create_bool(self, client: sy.Synnax) -> None:
        """Should create a channel with a BOOLEAN data type"""
        idx = client.channels.create(
            name=channel_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        ch = client.channels.create(
            name=channel_name(), data_type=sy.DataType.BOOLEAN, index=idx.key
        )
        assert ch.data_type == sy.DataType.BOOLEAN
        res = client.channels.retrieve(ch.key)
        assert res.data_type == sy.DataType.BOOLEAN

    def test_create_virtual(self, client: sy.Synnax) -> None:
        """Should create a virtual channel"""
        channel = client.channels.create(
            name=channel_name(), data_type=sy.DataType.JSON, virtual=True
        )
        res = client.channels.retrieve(channel.key)
        assert res.virtual is True

    def test_create_virtual_from_class(self, client: sy.Synnax) -> None:
        """Should create a virtual channel from the class"""
        channel = sy.Channel(
            name=channel_name(), data_type=sy.DataType.JSON, virtual=True
        )
        channel = client.channels.create(channel)
        res = client.channels.retrieve(channel.key)
        assert res.virtual is True

    def test_retrieve_calculated(self, client: sy.Synnax) -> None:
        """Should read a channel that a calculation writes as calculated, and a plain
        virtual channel as not calculated."""
        calculated = client.channels.retrieve(
            client.calculations.create(
                name=channel_name(), expression="return 1 + 1"
            ).output
        )
        plain = client.channels.create(
            name=channel_name(), data_type=sy.DataType.FLOAT32, virtual=True
        )
        assert client.channels.retrieve(calculated.key).calculated is True
        assert calculated.virtual is True
        assert client.channels.retrieve(plain.key).calculated is False
        assert calculated.to_payload().calculated is True

    def test_retrieve_calculated_without_calculation_key(
        self, client: sy.Synnax
    ) -> None:
        """Should retrieve a calculated channel whose response holds the key of its
        calculation, and keep the key off the channel."""
        created = client.calculations.create(
            name=channel_name(), expression="return 1 + 1"
        )
        channel = client.channels.retrieve(created.output)
        assert channel.calculated is True
        assert not hasattr(channel, "calculation")

    def test_create_index_without_data_type(self, client: sy.Synnax) -> None:
        """Should default an index channel created without a data type to a
        timestamp."""
        channel = client.channels.create(name=channel_name(), is_index=True)
        assert channel.data_type == sy.DataType.TIMESTAMP

    @pytest.mark.multi_node
    def test_create_with_leaseholder(self, client: sy.Synnax) -> None:
        """Should create a channel with a leaseholder"""
        channel = client.channels.create(
            name=channel_name(), data_type=sy.DataType.JSON, leaseholder=2, virtual=True
        )
        res = client.channels.retrieve(channel.key)
        assert res.leaseholder == 2

    def test_create_with_leaseholder_not_found(self, client: sy.Synnax) -> None:
        """Should raise a QueryError when leaseholder not found"""
        with pytest.raises(sy.QueryError):
            client.channels.create(
                name=channel_name(),
                data_type=sy.DataType.JSON,
                leaseholder=1234,
                virtual=True,
            )

    def test_create_invalid_nptype(self, client: sy.Synnax) -> None:
        """Should throw a Validation Error when passing invalid numpy data type"""
        with pytest.raises(TypeError):
            client.channels.create(data_type=np.csingle)

    def test_retrieve_by_key(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should retrieve channels using a list of keys"""
        res_channels = client.channels.retrieve(
            [channel.key for channel in indexed_pair]
        )
        assert len(res_channels) == 2
        for i, channel in enumerate(res_channels):
            assert indexed_pair[i].key == channel.key
            assert isinstance(indexed_pair[i].data_type.density, sy.Density)

    def test_retrieve_by_key_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when key not found"""
        with pytest.raises(sy.NotFoundError, match="Found no channel where key = 1234"):
            client.channels.retrieve(1234)

    def test_retrieve_by_list_of_names(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should retrieve channels using list of names"""
        names = [ch.name for ch in indexed_pair]
        res_channels = client.channels.retrieve(names)
        assert len(res_channels) >= 2
        for channel in res_channels:
            assert channel.name in names

    def test_retrieve_list_of_names_not_found(self, client: sy.Synnax) -> None:
        """Should retrieve an empty list when can't find channels"""
        fake_names = ["fake1", "fake2", "fake3"]
        results = client.channels.retrieve(fake_names)
        assert len(results) == 0

    def test_retrieve_empty_list(self, client: sy.Synnax) -> None:
        """Should retrieve no channels for an empty list."""
        client.channels.create(
            name=channel_name(), data_type=sy.DataType.FLOAT32, virtual=True
        )
        assert client.channels.retrieve([]) == []

    def test_retrieve_list_of_keys_not_found(self, client: sy.Synnax) -> None:
        """Should retrieve an empty list when can't find channels"""
        fake_keys = [1234, 5781, 99123]
        assert client.channels.retrieve(fake_keys) == []

    def test_retrieve_digits_as_a_path(self, client: sy.Synnax) -> None:
        """Should read a string of digits as a path, and an int as a key."""
        ch = client.channels.create(
            data_type=sy.DataType.FLOAT32, name=channel_name(), virtual=True
        )
        with pytest.raises(sy.NotFoundError, match=f"{ch.key} does not exist"):
            client.channels.retrieve(str(ch.key))
        assert client.channels.retrieve(ch.key).name == ch.name

    def test_retrieve_names_exactly(self, client: sy.Synnax) -> None:
        """Should match each name in a list exactly and never as a pattern"""
        prefix = channel_name()
        a, _ = client.channels.create(
            [
                sy.Channel(name=f"{prefix}_a", virtual=True, data_type="float32"),
                sy.Channel(name=f"{prefix}_b", virtual=True, data_type="float32"),
            ]
        )
        res = client.channels.retrieve([a.name, f"{prefix}_[ab]"])
        assert [ch.key for ch in res] == [a.key]

    def test_retrieve_where(self, client: sy.Synnax) -> None:
        """Should retrieve the channels that a where selects"""
        prefix = channel_name()
        a, _, c = client.channels.create(
            [
                sy.Channel(name=f"{prefix}_a", virtual=True, data_type="float32"),
                sy.Channel(name=f"{prefix}_b", virtual=True, data_type="float64"),
                sy.Channel(name=f"{prefix}_c", virtual=True, data_type="float32"),
            ]
        )
        res = client.channels.retrieve(
            where=sy.channel.Where(
                name=filter.String(regex=f"^{prefix}"),
                data_type=filter.Set[sy.DataType](eq=sy.DataType.FLOAT32),
            )
        )
        assert sorted(ch.key for ch in res) == sorted([a.key, c.key])

    def test_retrieve_where_and_filters(self, client: sy.Synnax) -> None:
        """Should keep the channels that the names, the where, and the filters all
        select"""
        prefix = channel_name()
        a, b, c = client.channels.create(
            [
                sy.Channel(name=f"{prefix}_a", virtual=True, data_type="float32"),
                sy.Channel(name=f"{prefix}_b", virtual=True, data_type="float64"),
                sy.Channel(name=f"{prefix}_c", virtual=True, data_type="float32"),
            ]
        )
        res = client.channels.retrieve(
            [a.name, b.name, c.name],
            where=sy.channel.Where(
                not_=sy.channel.Where(key=filter.Set[sy.channel.Key](eq=c.key))
            ),
            data_types=["float32"],
        )
        assert [ch.key for ch in res] == [a.key]

    def test_count_limited(self, client: sy.Synnax) -> None:
        """Should count a stored channel toward the channel limit and leave out a
        virtual one.
        """
        before = client.channels.count_limited()
        index = client.channels.create(
            name=channel_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        client.channels.create(
            name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT64
        )
        assert client.channels.count_limited() == before + 1
        client.channels.delete(index.key)
        assert client.channels.count_limited() == before

    def test_delete_by_key(self, client: sy.Synnax) -> None:
        """Should delete channels using a list of keys"""
        channels = client.channels.create(
            [
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
            ]
        )
        keys = [channel.key for channel in channels]
        client.channels.delete(keys)
        assert client.channels.retrieve(keys) == []

    def test_delete_by_name(self, client: sy.Synnax) -> None:
        """Should delete channels using a list of names"""
        channels = client.channels.create(
            [
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
            ]
        )
        names = [channel.name for channel in channels]
        client.channels.delete(names)
        results = client.channels.retrieve(names)
        assert len(results) == 0

    def test_delete_refused_by_task_config(
        self, client: sy.Synnax, virtual_channel: sy.Channel
    ) -> None:
        """Should refuse deleting a channel that a task config names"""
        rack = client.racks.create(name=channel_name())
        device = client.modbus.servers.create(
            sy.modbus.server.Server(
                rack=rack.key,
                name="plc",
                connection=sy.modbus.server.TCPConnection(
                    address=net.Address(host="127.0.0.1")
                ),
            )
        )
        task = client.tasks.create(
            name="read",
            type="modbus_read",
            rack=rack.key,
            config={
                "device": str(device.key),
                "channels": [
                    {"type": "coil", "key": "coil", "channel": virtual_channel.key}
                ],
            },
        )
        with pytest.raises(
            sy.ValidationError,
            match=(
                f"cannot delete channel {virtual_channel.name} because task "
                f"{task.name} uses it"
            ),
        ):
            client.channels.delete(virtual_channel.key)
        client.tasks.delete(task.key)
        client.channels.delete(virtual_channel.key)

    def test_delete_and_recreate_with_same_name(self, client: sy.Synnax) -> None:
        """Should be able to delete, recreate, and then query a channel with the same
        name."""
        name = channel_name()
        ch = client.channels.create(
            sy.Channel(
                name=name,
                virtual=True,
                data_type=sy.DataType.FLOAT64,
            ),
            retrieve_if_name_exists=True,
        )
        ch_retrieved = client.channels.retrieve(name)
        assert ch.key == ch_retrieved.key
        client.channels.delete(name)
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(ch.key)
        ch2 = client.channels.create(
            sy.Channel(
                name=name,
                virtual=True,
                data_type=sy.DataType.FLOAT64,
            ),
            retrieve_if_name_exists=True,
        )
        assert ch2.key != ch.key
        ch2_retrieved = client.channels.retrieve(name)
        assert ch2.key == ch2_retrieved.key
        assert [c.key for c in client.channels.retrieve([name])] == [ch2.key]

    def test_single_rename(self, client: sy.Synnax) -> None:
        """Should rename a single channel"""
        name = channel_name()
        channel = client.channels.create(
            sy.Channel(
                name=name,
                virtual=True,
                data_type=sy.DataType.FLOAT64,
            )
        )
        new_name = channel_name()
        client.channels.rename(channel.key, new_name)
        retrieved = client.channels.retrieve(new_name)
        assert retrieved.name == new_name
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(name)

    def test_rename_retrieved_channel(self, client: sy.Synnax) -> None:
        """Should give a retrieved channel its new name when it renames itself"""
        name = channel_name()
        client.channels.create(
            sy.Channel(name=name, virtual=True, data_type=sy.DataType.FLOAT64)
        )
        channel = client.channels.retrieve(name)
        new_name = channel_name()
        channel.rename(new_name)
        assert channel.name == new_name
        assert client.channels.retrieve(new_name).key == channel.key

    def test_rename_refused_keeps_name(self, client: sy.Synnax) -> None:
        """Should keep a channel's name when the Core refuses its rename"""
        name = channel_name()
        channel = client.channels.create(
            sy.Channel(name=name, virtual=True, data_type=sy.DataType.FLOAT64)
        )
        client.channels.delete(channel.key)
        with pytest.raises(
            sy.NotFoundError,
            match=re.escape(
                f"requests.0: Channels with keys [{channel.key}] not found"
            ),
        ):
            channel.rename(channel_name())
        assert channel.name == name

    def test_multiple_rename(self, client: sy.Synnax) -> None:
        """Should rename multiple channels"""
        channels = client.channels.create(
            [
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
            ]
        )
        new_names = [channel_name(), channel_name()]
        client.channels.rename([channel.key for channel in channels], new_names)
        for name in new_names:
            retrieved = client.channels.retrieve(name)
            assert retrieved.name == name

    def test_multiple_rename_missing_key(self, client: sy.Synnax) -> None:
        """Should rename no channel when one key of the batch does not exist"""
        kept, removed = client.channels.create(
            [
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
                sy.Channel(
                    name=channel_name(),
                    virtual=True,
                    data_type=sy.DataType.FLOAT64,
                ),
            ]
        )
        client.channels.delete(removed.key)
        with pytest.raises(
            sy.NotFoundError,
            match=re.escape(
                f"requests.1: Channels with keys [{removed.key}] not found"
            ),
        ):
            client.channels.rename(
                [kept.key, removed.key], [channel_name(), channel_name()]
            )
        assert client.channels.retrieve(kept.key).name == kept.name

    @pytest.fixture(scope="class")
    @classmethod
    def hundred_channels(cls, client: sy.Synnax) -> list[sy.Channel]:
        data = [
            sy.Channel(
                name=f"sensor_{i + 1}_{channel_name()}",
                virtual=True,
                data_type=sy.DataType.FLOAT64,
            )
            for i in range(100)
        ]
        return client.channels.create(data)

    def test_create_list(self, hundred_channels: list[sy.Channel]) -> None:
        """Should create a list of 100 valid channels"""
        assert len(hundred_channels) == 100
        for channel in hundred_channels:
            assert channel.name.startswith("sensor")
            assert channel.key != 0

    def test_retrieve_list(
        self, client: sy.Synnax, hundred_channels: list[sy.Channel]
    ) -> None:
        """Should retrieve a list of 100 valid channels"""
        names = [ch.name for ch in hundred_channels]
        res_channels = client.channels.retrieve(names)
        assert len(res_channels) == 100
        for channel in res_channels:
            assert channel.name.startswith("sensor")
            assert channel.key != 0
            assert isinstance(channel.data_type.density, sy.Density)

    def test_retrieve_zero_key_single(self, client: sy.Synnax) -> None:
        """Should retrieve a channel with a key of zero"""
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(0)

    def test_retrieve_zero_key_multiple(self, client: sy.Synnax) -> None:
        """Should retrieve no channels for keys of zero"""
        assert client.channels.retrieve([0, 0, 0]) == []


@pytest.mark.channel
class TestChannelRetrieveFilters:
    """Tests the filters accepted by the channel client's retrieve method."""

    @pytest.fixture(scope="class")
    @classmethod
    def prefix(cls) -> str:
        return channel_name()

    @pytest.fixture(scope="class")
    @classmethod
    def create_channels(
        cls, client: sy.Synnax, prefix: str
    ) -> tuple[sy.Channel, sy.Channel, sy.Channel]:
        idx = client.channels.create(name=f"{prefix}_idx", is_index=True)
        data = client.channels.create(
            name=f"{prefix}_data", index=idx.key, data_type=sy.DataType.FLOAT32
        )
        virt = client.channels.create(
            name=f"{prefix}_virt", virtual=True, data_type=sy.DataType.FLOAT64
        )
        return idx, data, virt

    @staticmethod
    def names(channels: tuple[sy.Channel, ...]) -> list[str]:
        return [ch.name for ch in channels]

    @staticmethod
    def keys(channels: list[sy.Channel]) -> set[sy.channel.Key]:
        return {ch.key for ch in channels}

    def test_search_term(
        self,
        client: sy.Synnax,
        prefix: str,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should retrieve channels whose names match the search term"""

        def check() -> None:
            res = client.channels.retrieve(search_term=prefix)
            assert self.keys(list(create_channels)) <= self.keys(res)

        assert_eventually(check)

    def test_single_with_filter(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should apply filters to a single key or name"""
        virt = create_channels[2]
        assert client.channels.retrieve(virt.name, virtual=True).key == virt.key
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(virt.key, virtual=False)

    def test_data_types(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should keep only channels with one of the data types"""
        res = client.channels.retrieve(
            self.names(create_channels), data_types=[sy.DataType.FLOAT32, "float64"]
        )
        assert self.keys(res) == {create_channels[1].key, create_channels[2].key}

    def test_not_data_types(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should drop channels with one of the data types"""
        res = client.channels.retrieve(
            self.names(create_channels), not_data_types=[sy.DataType.TIMESTAMP]
        )
        assert self.keys(res) == {create_channels[1].key, create_channels[2].key}

    def test_virtual(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should keep only virtual or only non-virtual channels"""
        names = self.names(create_channels)
        assert self.keys(client.channels.retrieve(names, virtual=True)) == {
            create_channels[2].key
        }
        assert self.keys(client.channels.retrieve(names, virtual=False)) == {
            create_channels[0].key,
            create_channels[1].key,
        }

    def test_calculated(self, client: sy.Synnax) -> None:
        """Should keep only the channels that calculations write or only the others"""
        prefix = random_name()
        plain = client.channels.create(
            name=f"{prefix}_plain", data_type=sy.DataType.FLOAT32, virtual=True
        )
        calc = client.calculations.create(name=f"{prefix}_out", expression="return 2")
        keys = [plain.key, calc.output]
        assert self.keys(client.channels.retrieve(keys, calculated=True)) == {
            calc.output
        }
        assert self.keys(client.channels.retrieve(keys, calculated=False)) == {
            plain.key
        }
        either = client.channels.retrieve(
            keys, or_=[{"virtual": False}, {"calculated": True}]
        )
        assert self.keys(either) == {calc.output}

    def test_is_index(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should keep only index or only non-index channels"""
        names = self.names(create_channels)
        assert self.keys(client.channels.retrieve(names, is_index=True)) == {
            create_channels[0].key
        }
        assert self.keys(client.channels.retrieve(names, is_index=False)) == {
            create_channels[1].key,
            create_channels[2].key,
        }

    def test_builtin(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should keep only built-in or only other channels"""
        names = self.names(create_channels)
        assert client.channels.retrieve(names, builtin=True) == []
        assert len(client.channels.retrieve(names, builtin=False)) == 3

    def test_node_key(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should keep only channels leased by the node"""
        idx, data, _ = create_channels
        names = self.names((idx, data))
        res = client.channels.retrieve(names, node_key=idx.leaseholder)
        assert self.keys(res) == {idx.key, data.key}
        assert client.channels.retrieve(names, node_key=idx.leaseholder + 1) == []

    def test_limit(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should return at most the limit of the matching channels"""
        first = client.channels.retrieve(self.names(create_channels), limit=2)
        assert len(first) == 2
        assert self.keys(first) <= self.keys(list(create_channels))

    def test_fields(
        self,
        client: sy.Synnax,
        prefix: str,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should keep the channels that match every field"""
        idx, data, _ = create_channels
        res = client.channels.retrieve(
            name={"starts_with": prefix}, data_type=[sy.DataType.FLOAT32]
        )
        assert self.keys(res) == {data.key}
        res = client.channels.retrieve(
            name={"starts_with": prefix},
            leaseholder=idx.leaseholder,
            is_index=False,
            virtual=False,
        )
        assert self.keys(res) == {data.key}

    def test_plain_key_beside_fields(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should return one channel for a plain key or name beside other fields"""
        _, data, virt = create_channels
        assert client.channels.retrieve(key=virt.key, virtual=True).key == virt.key
        assert client.channels.retrieve(name=data.name, is_index=False).key == data.key
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(key=virt.key, virtual=False)

    def test_or(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should keep the channels that match any filter in or_"""
        idx, _, virt = create_channels
        res = client.channels.retrieve(or_=[{"name": idx.name}, {"key": [virt.key]}])
        assert self.keys(res) == {idx.key, virt.key}

    def test_one(
        self,
        client: sy.Synnax,
        prefix: str,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should return one channel for any filter when one is set"""
        virt = create_channels[2]
        found = client.channels.retrieve(
            name={"starts_with": prefix}, virtual=True, one=True
        )
        assert found.key == virt.key

    def test_single_with_limit(
        self,
        client: sy.Synnax,
        create_channels: tuple[sy.Channel, sy.Channel, sy.Channel],
    ) -> None:
        """Should reject a single key beside a limit, since a page could hide a
        match"""
        with pytest.raises(sy.ValidationError, match="cannot set a limit"):
            untyped(client.channels.retrieve)(create_channels[0].key, limit=1)

    def test_none_field(self, client: sy.Synnax) -> None:
        """Should reject a field set to None, even beside an empty list of keys"""
        with pytest.raises(sy.ValidationError, match="virtual is None"):
            untyped(client.channels.retrieve)(virtual=None)
        with pytest.raises(sy.ValidationError, match="virtual is None"):
            untyped(client.channels.retrieve)([], virtual=None)

    def test_no_params(self, client: sy.Synnax) -> None:
        """Should retrieve a list of channels when no key or name is given"""
        assert len(client.channels.retrieve(limit=1)) == 1


class TestChannelRetriever:
    """Tests methods internal to the channel retriever that are not publicly availble
    through the ChannelClient.
    """

    def test_look_up(self, client: sy.Synnax) -> None:
        """Should look up each key and path in order, a repeat included."""
        a = client.channels.create(
            data_type=sy.DataType.FLOAT32, name=channel_name(), virtual=True
        )
        b = client.channels.create(
            data_type=sy.DataType.FLOAT32, name=channel_name(), virtual=True
        )
        found = client.channels._retriever.look_up([a.key, b.name, a.name, b.key])
        assert [ch.key for ch in found] == [a.key, b.key, a.key, b.key]

    def test_look_up_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError naming each key that finds no channel when the
        lookups hold only keys.
        """
        with pytest.raises(
            sy.NotFoundError, match=re.escape("channels not found matching [1234]")
        ):
            client.channels._retriever.look_up(1234)

    def test_look_up_not_found_beside_a_path(self, client: sy.Synnax) -> None:
        """Should raise the Core's NotFoundError when lookups that hold a path find no
        channel at a key.
        """
        a = client.channels.create(
            data_type=sy.DataType.FLOAT32, name=channel_name(), virtual=True
        )
        with pytest.raises(sy.NotFoundError, match="1234 does not exist"):
            client.channels._retriever.look_up([1234, a.name])

    def test_look_up_keys_alone(self) -> None:
        """Should look up keys alone with one retrieve that is not strict, and return
        one channel for each key in order, a repeat included.
        """
        a = sy.channel.Payload(key=12, name="a", data_type=sy.DataType.FLOAT32)
        b = sy.channel.Payload(key=13, name="b", data_type=sy.DataType.FLOAT32)
        transport = MockUnaryClient(responses=[RetrieveResponse(channels=[a, b])])
        found = sy.channel.Retriever(client=transport).look_up([13, 12, 13])
        assert [ch.key for ch in found] == [13, 12, 13]
        assert len(transport.requests) == 1
        req = transport.requests[0]
        assert isinstance(req, RetrieveRequest)
        assert not req.strict

    def test_look_up_pattern(self, client: sy.Synnax) -> None:
        """Should read a pattern as an exact name and find no channel."""
        prefix = channel_name()
        for suffix in ("a", "b"):
            client.channels.create(
                data_type=sy.DataType.FLOAT32, name=f"{prefix}_{suffix}", virtual=True
            )
        with pytest.raises(sy.NotFoundError, match=rf"{prefix}_\[ab\] does not exist"):
            client.channels._retriever.look_up(f"{prefix}_[ab]")

    def test_look_up_found(self, client: sy.Synnax) -> None:
        """Should leave out a lookup that finds no channel."""
        a = client.channels.create(
            data_type=sy.DataType.FLOAT32, name=channel_name(), virtual=True
        )
        missing = channel_name()
        found = client.channels._retriever.look_up_found([a.name, missing])
        assert {k: ch.key for k, ch in found.items()} == {a.name: a.key}


@pytest.mark.channel
@pytest.mark.access
class TestChannelRetrieveAccess:
    @staticmethod
    def retrieving_client(client: sy.Synnax, ch: sy.Channel) -> sy.Synnax:
        """Returns the client of a new user that can retrieve only ch."""
        role = client.access.roles.create(sy.Role(name=f"retrieve_{random_name()}"))
        client.access.policies.create(
            sy.Policy(
                name="retrieve",
                objects=[ch.resource_id],
                actions=["retrieve"],
                role=role.key,
            )
        )
        username = str(uuid4())
        create_user(client, username, "retrieve", role.key)
        return sy.Synnax(
            host=HOST, port=PORT, username=username, password="retrieve", insecure=True
        )

    @pytest.mark.parametrize("hidden_by", ["key", "path"])
    def test_retrieve_keys_and_paths_denies_a_hidden_channel(
        self, client: sy.Synnax, hidden_by: str
    ) -> None:
        """Should deny a list of keys and paths that names a channel the caller cannot
        retrieve, as a list of keys or of paths alone does"""
        shown, hidden = (
            client.channels.create(
                name=channel_name(), data_type=sy.DataType.FLOAT32, virtual=True
            )
            for _ in range(2)
        )
        user_client = self.retrieving_client(client, shown)
        channels: list[int | str] = (
            [hidden.key, shown.name] if hidden_by == "key" else [shown.key, hidden.name]
        )
        with pytest.raises(
            sy.AccessDenied, match=f"cannot retrieve channel:{hidden.key}:"
        ):
            user_client.channels.retrieve(channels)


@pytest.mark.framer
class TestChannelWriteRead:
    def test_write_read(self, client: sy.Synnax) -> None:
        """Should create a channel and write then read from it"""
        channel = client.channels.create(
            sy.Channel(
                name=channel_name(),
                is_index=True,
                data_type=sy.DataType.TIMESTAMP,
            )
        )
        d = seconds_linspace(1, count=10)
        start = 1 * sy.TimeSpan.SECOND
        channel.write(start, d)
        data = channel.read(start, start + len(d) * sy.TimeSpan.SECOND)
        assert data.time_range is not None
        assert data.time_range.start == start
        assert len(d) == len(data)
        assert data.time_range.end == (
            start + (len(d) - 1) * sy.TimeSpan.SECOND + sy.TimeSpan.NANOSECOND
        )
        assert np.array_equal(data, d)

    def test_read_crude_range(self, client: sy.Synnax) -> None:
        """Should read the range given as a tuple or a mapping"""
        channel = client.channels.create(
            sy.Channel(
                name=channel_name(),
                is_index=True,
                data_type=sy.DataType.TIMESTAMP,
            )
        )
        d = seconds_linspace(1, count=10)
        start = 1 * sy.TimeSpan.SECOND
        end = start + len(d) * sy.TimeSpan.SECOND
        channel.write(start, d)
        assert np.array_equal(channel.read((start, end)), d)
        assert np.array_equal(channel.read({"start": start, "end": end}), d)


@pytest.mark.channel
class TestChannelGroup:
    def test_create_in_group(self, client: sy.Synnax) -> None:
        """Should create a channel in a group and retrieve it by that group."""
        g = client.groups.create(channel_name(), scope="channel")
        ch = client.channels.create(
            name=channel_name(),
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
            group=g.key,
        )
        assert ch.group == g.key
        assert [c.key for c in client.channels.retrieve(groups=[g.key])] == [ch.key]

    def test_retrieve_within(self, client: sy.Synnax) -> None:
        """Should retrieve the channels in a group and in the groups under it, and
        leave out the channels beside it."""
        top = client.groups.create(channel_name(), scope="channel")
        child = client.groups.create(
            channel_name(), parent=sy.group.resource_id(top.key)
        )
        beside = client.groups.create(channel_name(), scope="channel")
        direct, nested, _ = (
            client.channels.create(
                name=channel_name(),
                data_type=sy.DataType.FLOAT32,
                virtual=True,
                group=g.key,
            )
            for g in (top, child, beside)
        )
        got = client.channels.retrieve(within=top.key)
        assert sorted(c.key for c in got) == sorted([direct.key, nested.key])
        assert [c.key for c in client.channels.retrieve(groups=top.key)] == [direct.key]

    def test_set_group(self, client: sy.Synnax) -> None:
        """Should move a channel into a group and back out of it."""
        g = client.groups.create(channel_name(), scope="channel")
        ch = client.channels.create(
            name=channel_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        assert ch.group is None
        client.channels.set_group(ch.key, g.key)
        assert client.channels.retrieve(ch.key).group == g.key
        client.channels.set_group(ch.key)
        assert client.channels.retrieve(ch.key).group is None

    def test_retrieve_by_path(self, client: sy.Synnax) -> None:
        """Should retrieve a channel by a path as a value, a list, or a where line."""
        g = client.groups.create(channel_name(), scope="channel")
        ch = client.channels.create(
            name=channel_name(),
            data_type=sy.DataType.FLOAT32,
            virtual=True,
            group=g.key,
        )
        path = f"{g.name}.{ch.name}"
        for got in (
            client.channels.retrieve(path=path),
            client.channels.retrieve(path=[path]),
            client.channels.retrieve(and_=[{"path": path}]),
        ):
            assert [c.key for c in got] == [ch.key]

    def in_folder(self, client: sy.Synnax) -> tuple[sy.Channel, str]:
        g = client.groups.create(channel_name(), scope="channel")
        ch = client.channels.create(
            name=channel_name(),
            data_type=sy.DataType.FLOAT32,
            virtual=True,
            group=g.key,
        )
        return ch, f"{g.name}.{ch.name}"

    def test_top_level(self, client: sy.Synnax) -> None:
        """Should return the channel of a name that is in no group, and nothing for a
        name that finds none.
        """
        ch, _ = self.in_folder(client)
        top = client.channels.create(
            name=ch.name, data_type=sy.DataType.FLOAT32, virtual=True
        )
        found = client.channels._retriever.top_level([ch.name, channel_name()])
        assert [c.key for c in found] == [top.key]

    def test_retrieve_one_by_path(self, client: sy.Synnax) -> None:
        """Should look up one channel in a folder by its path."""
        ch, path = self.in_folder(client)
        assert client.channels.retrieve(path).key == ch.key

    def test_refuse_a_name_only_a_folder_holds(self, client: sy.Synnax) -> None:
        """Should refuse the bare name of a channel in a folder, naming its path."""
        ch, path = self.in_folder(client)
        with pytest.raises(
            sy.NotFoundError, match=rf"{ch.name} does not exist. Did you mean {path}\?"
        ):
            client.channels.retrieve(ch.name)

    def test_retrieve_keys_and_paths(self, client: sy.Synnax) -> None:
        """Should retrieve a list of keys and paths, leaving out a miss and a bare name
        in a folder.
        """
        ch, path = self.in_folder(client)
        top = client.channels.create(
            name=channel_name(), data_type=sy.DataType.FLOAT32, virtual=True
        )
        refs: list[sy.channel.Lookup] = [path, top.key, ch.name, channel_name()]
        got = client.channels.retrieve(refs)
        assert sorted(c.key for c in got) == sorted([ch.key, top.key])

    def test_read_digits_in_a_list_as_a_path(self, client: sy.Synnax) -> None:
        """Should read a list member that holds only digits as a path."""
        top = client.channels.create(
            name=channel_name(), data_type=sy.DataType.FLOAT32, virtual=True
        )
        got = client.channels.retrieve([str(top.key), top.name])
        assert [c.key for c in got] == [top.key]

    def test_delete_by_path(self, client: sy.Synnax) -> None:
        """Should delete a channel in a folder by its path."""
        ch, path = self.in_folder(client)
        client.channels.delete(path)
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(ch.key)

    def test_write_and_read_by_path(self, client: sy.Synnax) -> None:
        """Should write a frame keyed by a path that the writer opened with, and key the
        frames that a read by that path returns by it.
        """
        g = client.groups.create(channel_name(), scope="channel")
        idx = client.channels.create(
            name=channel_name(),
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
            group=g.key,
        )
        data = client.channels.create(
            name=channel_name(),
            data_type=sy.DataType.FLOAT64,
            index=idx.key,
            group=g.key,
        )
        idx_path, data_path = f"{g.name}.{idx.name}", f"{g.name}.{data.name}"
        start = sy.Timestamp.now()
        with client.open_writer(start=start, channels=[idx_path, data_path]) as w:
            w.write({idx_path: [start], data_path: [1.5]})
        frame = client.read(
            sy.TimeRange(start, start + sy.TimeSpan.SECOND), [idx_path, data_path]
        )
        assert frame[data_path].to_numpy().tolist() == [1.5]


@pytest.mark.channel
class TestChannelUses:
    def test_include_uses(self, client: sy.Synnax) -> None:
        """Should list a schematic that reads the channel."""
        ch = client.channels.create(
            name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        project = client.projects.create(name=f"uses-{channel_name()}")
        diagram = client.schematics.create(
            sy.Schematic(
                project=project.key,
                name="Uses",
                nodes=[
                    schematic.Node(
                        key="value",
                        position=spatial.XY(x=0, y=0),
                        config=schematic.ReadoutNodeConfig(channel=ch.key),
                    )
                ],
            )
        )
        res = client.channels.retrieve(ch.key, include_uses=True)
        assert res.uses is not None
        assert [(u.id.type, u.id.key, u.direction) for u in res.uses] == [
            ("schematic", str(diagram.key), "read")
        ]

    def test_uses_empty(self, client: sy.Synnax) -> None:
        """Should return empty uses for a channel that nothing uses."""
        ch = client.channels.create(
            name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        assert client.channels.retrieve(ch.key, include_uses=True).uses == []

    def test_uses_not_asked(self, client: sy.Synnax) -> None:
        """Should leave uses out when the retrieve does not ask for them."""
        ch = client.channels.create(
            name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        assert client.channels.retrieve(ch.key).uses is None

    def test_used(self, client: sy.Synnax) -> None:
        """Should keep only used or only unused channels."""
        used, unused = (
            client.channels.create(
                name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
            )
            for _ in range(2)
        )
        project = client.projects.create(name=f"used-{channel_name()}")
        client.schematics.create(
            sy.Schematic(
                project=project.key,
                name="Used",
                nodes=[
                    schematic.Node(
                        key="value",
                        position=spatial.XY(x=0, y=0),
                        config=schematic.ReadoutNodeConfig(channel=used.key),
                    )
                ],
            )
        )
        keys = [used.key, unused.key]
        assert [c.key for c in client.channels.retrieve(keys, used=True)] == [used.key]
        assert [c.key for c in client.channels.retrieve(keys, used=False)] == [
            unused.key
        ]

    def test_used_calculation(self, client: sy.Synnax) -> None:
        """Should count the input and output of a calculation."""
        source, output = (
            client.channels.create(
                name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
            )
            for _ in range(2)
        )
        client.calculations.create(
            output=output.key, expression=f"return {source.name} * 2"
        )
        keys = [source.key, output.key]
        assert {c.key for c in client.channels.retrieve(keys, used=True)} == set(keys)
        assert not client.channels.retrieve(keys, used=False)

    def test_used_arc(self, client: sy.Synnax) -> None:
        """Should count a channel that only a stored Arc reads."""
        ch = client.channels.create(
            name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        arc = client.arcs.create(
            name=channel_name(),
            mode="text",
            text=sy.Text(raw=f"func f() f32 {{\n    return {ch.name}\n}}"),
        )

        def compiled() -> None:
            assert client.arcs.retrieve(key=arc.key).reads == [ch.key]

        assert_eventually(compiled)
        matches = client.channels.retrieve([ch.key], used=True, include_uses=True)
        assert [c.key for c in matches] == [ch.key]
        assert matches[0].uses
        assert matches[0].uses[0].id.type == "arc"

    def test_retrieved_channel_reads_builtin(self, client: sy.Synnax) -> None:
        """Should read the built-in flag on each channel that a retrieve returns."""
        assert client.channels.retrieve("sy_task_cmd").builtin is True
        made = client.channels.create(
            name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        assert client.channels.retrieve(made.key).builtin is False

    def test_retrieve_builtin(self, client: sy.Synnax) -> None:
        """Should retrieve the built-in channels through the built-in filter."""
        cmd = client.channels.retrieve("sy_task_cmd")
        plain = client.channels.create(
            name=channel_name(), virtual=True, data_type=sy.DataType.FLOAT32
        )
        keys = [ch.key for ch in client.channels.retrieve(builtin=True)]
        assert cmd.key in keys
        assert plain.key not in keys


class TestChannelPayload:
    """Tests the conversion of a channel to its payload."""

    def test_keeps_concurrency(self) -> None:
        """Should keep the concurrency policy of the channel in its payload."""
        ch = sy.Channel(
            name=channel_name(),
            data_type=sy.DataType.FLOAT32,
            virtual=True,
            concurrency=control.Concurrency.shared,
        )
        assert ch.to_payload().concurrency == control.Concurrency.shared
