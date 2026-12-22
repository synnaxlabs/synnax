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
from x.strings import random_name


def _virtual(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=random_name(), data_type=sy.DataType.FLOAT64, virtual=True
    )


def _calculated_keys(client: sy.Synnax, *keys: int) -> set[int]:
    found = client.channels.retrieve(key=list(keys), calculated=True)
    return {ch.key for ch in found}


@pytest.mark.calculation
class TestCalculationCreateCheck:
    def test_name_that_exists(self, client: sy.Synnax) -> None:
        """Should refuse a new output named like a channel, and change nothing"""
        src = _virtual(client)
        taken = _virtual(client)
        with pytest.raises(sy.ValidationError, match="already exists"):
            client.calculations.create(
                name=taken.name, expression=f"return {src.name} * 2"
            )
        assert _calculated_keys(client, taken.key) == set()
        named = client.channels.retrieve(name=taken.name)
        assert named.key == taken.key
        assert named.virtual
        assert not named.calculated

    def test_existing_virtual_output(self, client: sy.Synnax) -> None:
        """Should count an existing virtual output as calculated and still virtual"""
        src = _virtual(client)
        out = _virtual(client)
        calc = client.calculations.create(
            output=out.key, expression=f"return {src.name} * 2"
        )
        assert calc.output == out.key
        assert _calculated_keys(client, out.key) == {out.key}
        virtual = client.channels.retrieve(key=[out.key], virtual=True)
        assert [ch.key for ch in virtual] == [out.key]
        assert client.channels.retrieve(key=[out.key], virtual=False) == []
        assert client.channels.retrieve(out.key).calculated

    def test_stored_output(self, client: sy.Synnax) -> None:
        """Should refuse a stored channel as the output"""
        src = _virtual(client)
        index = client.channels.create(
            name=random_name(), data_type=sy.DataType.TIMESTAMP, is_index=True
        )
        stored = client.channels.create(
            name=random_name(), data_type=sy.DataType.FLOAT64, index=index.key
        )
        with pytest.raises(
            sy.ValidationError, match="stores its samples, so no calculation writes it"
        ):
            client.calculations.create(
                output=stored.key, expression=f"return {src.name} * 2"
            )
        assert _calculated_keys(client, stored.key) == set()

    def test_name_and_output(self, client: sy.Synnax) -> None:
        """Should refuse both a name and an output"""
        src = _virtual(client)
        out = _virtual(client)
        name = random_name()
        # Both arguments on purpose: the Core must refuse what the overloads forbid.
        both: dict[str, Any] = {
            "output": out.key,
            "name": name,
            "expression": f"return {src.name} * 2",
        }
        with pytest.raises(
            sy.ValidationError,
            match="only a calculation that names no output makes one",
        ):
            client.calculations.create(**both)
        assert _calculated_keys(client, out.key) == set()
        assert client.channels.retrieve(name=[name]) == []
