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
from synnax.channel.client import Channel
from x.strings import random_name

# The key of psi as the first unit of a channel.
_PSI = 7483


def _create(client: sy.Synnax, unit: str = "") -> Channel:
    return client.channels.create(
        name=f"unit_{random_name()}",
        data_type=sy.DataType.FLOAT32,
        virtual=True,
        unit=unit,
    )


@pytest.mark.channel
class TestChannelUnit:
    def test_create_with_a_unit(self, client: sy.Synnax) -> None:
        """Should store the symbol of the unit."""
        ch = _create(client, " PSI")
        assert ch.unit == "psi"
        retrieved = client.channels.retrieve(ch.key)
        assert retrieved.unit == "psi"
        assert retrieved.units == {0: "psi"}

    def test_create_a_channel_object_with_a_unit(self, client: sy.Synnax) -> None:
        """Should keep the unit of a channel built before its create."""
        ch = client.channels.create(
            Channel(
                handle=f"unit_{random_name()}",
                data_type=sy.DataType.FLOAT32,
                virtual=True,
                unit="bar",
            )
        )
        assert ch.unit == "bar"

    def test_default_to_no_unit(self, client: sy.Synnax) -> None:
        """Should create a channel with no unit when none is given."""
        assert _create(client).unit == ""

    def test_change_the_unit(self, client: sy.Synnax) -> None:
        """Should change the unit of new samples, and keep the one from before."""
        ch = _create(client, "psi")
        client.channels.dispatch(
            ch.key, [sy.channel.set_unit(sy.channel.SetUnitPayload(unit="bar"))]
        )
        ch = client.channels.retrieve(ch.key)
        assert ch.unit == "bar"
        assert sorted((ch.units or {}).values()) == ["bar", "psi"]

    def test_set_and_label(self, client: sy.Synnax) -> None:
        """Should set a first unit, then correct it and label the old samples."""
        ch = _create(client)
        client.channels.dispatch(
            ch.key,
            [
                sy.channel.set_unit(sy.channel.SetUnitPayload(unit="psi")),
                sy.channel.label_unit(
                    sy.channel.LabelUnitPayload(key=_PSI, unit="bar")
                ),
                sy.channel.label_unit(sy.channel.LabelUnitPayload(key=0, unit="V")),
            ],
        )
        retrieved = client.channels.retrieve(ch.key)
        assert retrieved.unit == "bar"
        assert retrieved.units == {0: "V", _PSI: "bar"}
        assert retrieved.unit_key == _PSI
