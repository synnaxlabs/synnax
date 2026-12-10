#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re

import synnax as sy

from common import Channels, channel_name
from conftest import CalculationStore, Client
from cost import QUERY_TIME, Cost
from log import Log
from test_cost import Account

USE1 = "linux-build-bot-i-0aaa"
USE2 = "linux-build-bot-i-0bbb"
CASTS = {
    "i8": sy.DataType.INT8,
    "i16": sy.DataType.INT16,
    "i32": sy.DataType.INT32,
    "i64": sy.DataType.INT64,
    "u8": sy.DataType.UINT8,
    "u16": sy.DataType.UINT16,
    "u32": sy.DataType.UINT32,
    "u64": sy.DataType.UINT64,
    "f32": sy.DataType.FLOAT32,
    "f64": sy.DataType.FLOAT64,
}
TERM = re.compile(
    r"(?P<cast>[iu](?:8|16|32|64)|f32|f64)\([^()]*\)|(?P<name>[A-Za-z_]\w*)|"
    r"(?P<point>\d+\.\d*)|\d+"
)


class TypedCalculations(CalculationStore):
    """Types the output of each calculation by its expression, as the Core does. A
    channel or a cast gives its data type, a literal takes the type of the terms beside
    it, and a lone literal is int64, or float64 with a point. Terms of two types refuse
    the expression, since Arc has no mixed-type arithmetic."""

    def type_of(self, expression: str) -> sy.DataType:
        found: set[sy.DataType] = set()
        literal = sy.DataType.INT64
        for m in TERM.finditer(expression.removeprefix("return ")):
            if m["cast"] is not None:
                found.add(CASTS[m["cast"]])
            elif m["name"] is None:
                literal = sy.DataType.FLOAT64 if m["point"] else sy.DataType.INT64
            elif m["name"] not in self.channels.stored:
                raise sy.ValidationError(f"undefined symbol: {m['name']}")
            else:
                found.add(sy.DataType(self.channels.stored[m["name"]].data_type))
        if len(found) > 1:
            raise sy.ValidationError(f"type mismatch: {sorted(map(str, found))}")
        return found.pop() if found else literal

    def create(self, *, name: str, expression: str) -> sy.calculation.Calculation:
        data_type = self.type_of(expression)
        calc = super().create(name=name, expression=expression)
        self.channels.stored[name].data_type = data_type
        return calc

    def set_expression(self, key: sy.calculation.Key, expression: str) -> None:
        data_type = self.type_of(expression)
        super().set_expression(key, expression)
        output = next(c.output for c in self.stored.values() if c.key == key)
        channel = next(c for c in self.channels.stored.values() if c.key == output)
        channel.data_type = data_type


def typed() -> Client:
    """A fake Core whose calculations type their outputs."""
    client = Client()
    client.calculations = TypedCalculations(client.channels)
    return client


def refresh(client: Client, *, regions: dict[str, str]) -> None:
    """Creates the cost channels and calculations for runners in the given regions,
    as a controller refresh does."""
    disabled = Channels(client=client, enabled=False)
    log = Log(client=client, channels=disabled, channel="log")
    cost = Cost(log=log, aws=Account())
    cost.known = sorted(regions)
    found = {f"i-0{r[-3:]}": {"region": region} for r, region in regions.items()}
    channels = Channels(client=client, enabled=True)
    index = sy.Channel(name=QUERY_TIME, data_type=sy.DataType.TIMESTAMP, is_index=True)
    channels.create("index", index)
    channels.data(index=client.channels.stored[QUERY_TIME], channels=cost.channels())
    for name, expression in cost.calculated(found).items():
        channels.calculated(name, expression=expression)


class TestCalculatedTypes:
    """Checks that the cost calculations compile as the Core types them."""

    def test_should_create_every_calculation_with_runners_in_both_regions(
        self,
    ) -> None:
        refresh(typed(), regions={USE1: "us-east-1", USE2: "us-east-2"})

    def test_should_create_every_calculation_with_runners_in_one_region(
        self,
    ) -> None:
        refresh(typed(), regions={USE1: "us-east-1"})

    def test_should_create_every_calculation_with_no_runners(self) -> None:
        refresh(typed(), regions={})

    def test_should_keep_a_region_rate_float32_when_its_last_runner_goes(
        self,
    ) -> None:
        client = typed()
        refresh(client, regions={USE1: "us-east-1", USE2: "us-east-2"})
        refresh(client, regions={USE1: "us-east-1"})
        rate = client.channels.stored["cost_use2_per_hour"]
        assert sy.DataType(rate.data_type) == sy.DataType.FLOAT32


class TestRestart:
    """Checks the calculations that a restart of the controller finds on the Core."""

    def test_should_reuse_each_calculation_after_a_restart(self) -> None:
        client = typed()
        refresh(client, regions={USE1: "us-east-1", USE2: "us-east-2"})
        stored = dict(client.calculations.stored)
        refresh(client, regions={USE1: "us-east-1", USE2: "us-east-2"})
        assert client.calculations.stored == stored
        assert client.calculations.set == []

    def test_should_set_the_region_rate_after_a_restart_with_a_new_runner(
        self,
    ) -> None:
        client = typed()
        refresh(client, regions={USE1: "us-east-1", USE2: "us-east-2"})
        refresh(client, regions={USE1: "us-east-1", USE2: "us-east-1"})
        rate = client.calculations.of("cost_use1_per_hour").expression
        a = channel_name("cost_per_hour", runner=USE1)
        b = channel_name("cost_per_hour", runner=USE2)
        assert rate == f"return {a} + {b}"
