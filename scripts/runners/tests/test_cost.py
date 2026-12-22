#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import datetime as dt
import json
import math
from collections.abc import Iterator, Sequence
from typing import Any

import pytest
import synnax as sy
from mypy_boto3_ce.literals import GranularityType, MetricType
from mypy_boto3_ce.type_defs import (
    DateIntervalTypeDef,
    ExpressionTypeDef,
    GroupDefinitionTypeDef,
    GroupTypeDef,
    MetricValueTypeDef,
)
from mypy_boto3_ec2.literals import InstanceTypeType
from mypy_boto3_ec2.type_defs import (
    DescribeSpotPriceHistoryResultTypeDef,
    ResponseMetadataTypeDef,
)
from mypy_boto3_pricing.type_defs import FilterTypeDef

from common import Channels, channel_name
from conftest import Client
from cost import (
    FETCHED,
    LIVE_INTERVAL,
    NAT_ONLY,
    OUR_REGIONS,
    Cost,
    Forecast,
    Metrics,
    Pricing,
    Products,
    Usage,
)
from log import Log

RUNNER = "windows-build-bot-i-0aaa"
OTHER = "windows-build-bot-i-0bbb"
RATE = channel_name("cost_per_hour", runner=RUNNER)
EBS = channel_name("ebs_cost_per_hour", runner=RUNNER)


def product(usd: str) -> str:
    """A Pricing API product with one on-demand price per unit."""
    dims = {"d": {"pricePerUnit": {"USD": usd}}}
    return json.dumps({"terms": {"OnDemand": {"t": {"priceDimensions": dims}}}})


class Unreachable:
    """Stands in for the Pricing and Cost Explorer clients: every call fails."""

    def get_products(
        self, *, ServiceCode: str, Filters: list[FilterTypeDef], MaxResults: int
    ) -> Products:
        raise ConnectionError("AWS unreachable")

    def get_cost_forecast(
        self,
        *,
        TimePeriod: DateIntervalTypeDef,
        Metric: MetricType,
        Granularity: GranularityType,
        Filter: ExpressionTypeDef,
    ) -> Forecast:
        raise ConnectionError("AWS unreachable")

    def get_cost_and_usage(
        self,
        *,
        TimePeriod: DateIntervalTypeDef,
        Granularity: GranularityType,
        Metrics: list[str],
        GroupBy: list[GroupDefinitionTypeDef] | None = None,
        Filter: ExpressionTypeDef | None = None,
        NextPageToken: str | None = None,
    ) -> Usage:
        raise ConnectionError("AWS unreachable")


class NatBill(Unreachable):
    """Stands in for Cost Explorer: one day of NAT gateway spend in us-east-2 with a
    credit, and each request."""

    def __init__(self, day: dt.date) -> None:
        self.day = day
        self.requests: list[dict[str, Any]] = []

    def get_cost_and_usage(self, **request: Any) -> Usage:
        self.requests.append(request)

        def group(record: str, usd: str) -> GroupTypeDef:
            amount: MetricValueTypeDef = {"Amount": usd, "Unit": "USD"}
            return {"Keys": ["us-east-2", record], "Metrics": {"UnblendedCost": amount}}

        day = self.day.isoformat()
        period: DateIntervalTypeDef = {"Start": day, "End": day}
        return {
            "ResultsByTime": [
                {
                    "TimePeriod": period,
                    "Total": {},
                    "Groups": [group("Usage", "1.08"), group("Credit", "-0.08")],
                    "Estimated": False,
                }
            ],
            "NextPageToken": "",
        }


class ListPrices:
    """Stands in for the Pricing client: free storage and a price for one instance
    type only."""

    def get_products(
        self, *, ServiceCode: str, Filters: list[FilterTypeDef], MaxResults: int
    ) -> Products:
        fields = {f["Field"]: f["Value"] for f in Filters}
        if fields.get("instanceType") == "t3.large":
            return {"PriceList": [product("0.5")]}
        if fields.get("productFamily") == "Storage":
            return {"PriceList": [product("0")]}
        return {"PriceList": []}


class SpotPrices:
    """Stands in for the EC2 client: two spot prices for c7a.2xlarge in us-east-2a,
    and none for anything else."""

    def describe_spot_price_history(
        self,
        *,
        InstanceTypes: Sequence[InstanceTypeType],
        ProductDescriptions: Sequence[str],
        AvailabilityZone: str,
        StartTime: dt.datetime,
        EndTime: dt.datetime,
    ) -> DescribeSpotPriceHistoryResultTypeDef:
        meta: ResponseMetadataTypeDef = {
            "RequestId": "",
            "HTTPStatusCode": 200,
            "HTTPHeaders": {},
            "RetryAttempts": 0,
        }
        if InstanceTypes != ["c7a.2xlarge"] or AvailabilityZone != "a":
            return {"SpotPriceHistory": [], "ResponseMetadata": meta}
        return {
            "SpotPriceHistory": [
                {"Timestamp": StartTime - dt.timedelta(hours=1), "SpotPrice": "0.2"},
                {"Timestamp": StartTime, "SpotPrice": "0.16"},
            ],
            "ResponseMetadata": meta,
        }


class Account:
    """Stands in for AWS: the given Pricing client, a Cost Explorer whose every call
    fails, no CloudWatch region, spot prices in us-east-2 only, and the given volumes.
    Without volumes, the volume lookup fails."""

    def __init__(
        self, *, pricing: Pricing | None = None, volumes: dict[str, int] | None = None
    ) -> None:
        self.pricing: Pricing = pricing or Unreachable()
        self.ec2 = {"us-east-2": SpotPrices()}
        self.ce = Unreachable()
        self.cloudwatch: dict[str, Metrics] = {}
        self.attached = volumes

    def volumes(self) -> dict[str, int]:
        if self.attached is None:
            raise ConnectionError("AWS unreachable")
        return self.attached


def found(*, running: bool) -> dict[str, dict]:
    return {"i-0aaa": {"running": running}}


@pytest.fixture
def cost(client: Client) -> Iterator[Cost]:
    log = Log(
        client=client,
        channels=Channels(client=client, enabled=False),
        channel="log",
    )
    c = Cost(log=log, aws=Account())
    now = sy.TimeStamp.now()
    # A fetch just ran, so step() only writes the live frame.
    c.attempted = now
    c.known = [RUNNER]
    c.latest = {RATE: 0.6, EBS: 0.1, FETCHED: int(now)}
    c.priced = {RUNNER: ("i-0aaa", 0.5, 0.1)}
    yield c
    c.close()


class TestLiveFrame:
    """Tests for the cost frame written between fetches."""

    def test_should_carry_every_cost_channel(self, cost: Cost) -> None:
        frame = cost.step(sy.TimeStamp.now(), known={RUNNER}, found=found(running=True))
        assert frame.keys() == cost.channels().keys()

    def test_should_follow_the_instance_state(self, cost: Cost) -> None:
        assert (
            cost.step(sy.TimeStamp.now(), known={RUNNER}, found=found(running=False))[
                RATE
            ]
            == 0.1
        )

    def test_should_keep_the_last_fetch_time(self, cost: Cost) -> None:
        frame = cost.step(sy.TimeStamp.now(), known={RUNNER}, found=found(running=True))
        assert frame[FETCHED] == cost.latest[FETCHED]

    def test_should_fill_channels_without_a_value_with_nan(self, cost: Cost) -> None:
        frame = cost.step(sy.TimeStamp.now(), known={RUNNER}, found=found(running=True))
        assert math.isnan(frame[channel_name("cost_mtd_est", runner=RUNNER)])

    def test_should_reprice_only_once_after_a_restart(self, cost: Cost) -> None:
        cost.priced = {}
        cost.step(sy.TimeStamp.now(), known={RUNNER}, found=found(running=True))
        assert cost.pending is not None
        cost.pending.exception()
        cost.step(sy.TimeStamp.now(), known={RUNNER}, found=found(running=True))
        assert cost.repriced
        assert cost.pending is None

    def test_should_write_once_per_live_interval(self, cost: Cost) -> None:
        now = sy.TimeStamp.now()
        assert cost.step(now, known={RUNNER}, found=found(running=True))
        assert (
            cost.step(
                now + sy.TimeSpan(LIVE_INTERVAL // 2),
                known={RUNNER},
                found=found(running=True),
            )
            == {}
        )
        assert cost.step(now + LIVE_INTERVAL, known={RUNNER}, found=found(running=True))


class TestState:
    """Tests for the cost state read back from the Core after a restart."""

    def test_should_restore_the_instance_types_from_their_channels(
        self, cost: Cost, client: Client
    ) -> None:
        for name in ("cost_c7i_xlarge_365d", "cost_total_365d", "nat_c6i_large_365d"):
            channel = sy.Channel(name=name, data_type=sy.DataType.FLOAT64, virtual=True)
            client.channels.create([channel], retrieve_if_name_exists=False)
        cost.create_state(client, known=set())
        assert cost.types == {"c7i_xlarge"}


class TestCalculated:
    """Tests for the expressions of the calculated cost channels."""

    def test_should_give_a_region_with_no_runners_a_float32_zero(
        self, cost: Cost
    ) -> None:
        out = cost.calculated({"i-0aaa": {"region": "us-east-1"}})
        assert out["cost_use1_per_hour"] == f"return {RATE}"
        assert out["cost_use2_per_hour"] == "return f32(0)"
        assert out["cost_per_hour"] == (
            "return cost_use1_per_hour + cost_use2_per_hour"
        )


class TestPriceTable:
    """Tests for the prices a restart looks up before the next fetch."""

    def test_should_keep_the_prices_that_resolve(self, client: Client) -> None:
        log = Log(
            client=client,
            channels=Channels(client=client, enabled=False),
            channel="log",
        )
        c = Cost(log=log, aws=Account(pricing=ListPrices(), volumes={}))
        c.known = [RUNNER, OTHER]
        instances = {
            "i-0aaa": {"type": "t3.large", "region": "us-east-1", "windows": True},
            "i-0bbb": {"type": "c7i.4xlarge", "region": "us-east-1", "windows": True},
        }
        assert c.price_table(instances) == {RUNNER: ("i-0aaa", 0.5, 0.0)}
        c.close()

    def test_should_price_a_spot_instance_at_its_latest_spot_price(
        self, client: Client
    ) -> None:
        log = Log(
            client=client,
            channels=Channels(client=client, enabled=False),
            channel="log",
        )
        c = Cost(log=log, aws=Account(pricing=ListPrices(), volumes={}))
        c.known = [RUNNER, OTHER]
        spot = {"region": "us-east-2", "windows": False, "spot": True, "zone": "a"}
        instances = {
            "i-0aaa": spot | {"type": "c7a.2xlarge"},
            "i-0bbb": spot | {"type": "r7a.xlarge"},
        }
        assert c.price_table(instances) == {RUNNER: ("i-0aaa", 0.16, 0.0)}
        c.close()


class TestNat:
    """Tests for the NAT gateway spend."""

    def test_should_read_gross_and_net_spend_in_one_query(self, client: Client) -> None:
        log = Log(
            client=client,
            channels=Channels(client=client, enabled=False),
            channel="log",
        )
        today = dt.date(2026, 12, 3)
        account = Account()
        account.ce = bill = NatBill(today - dt.timedelta(days=1))
        c = Cost(log=log, aws=account)
        values = c.nat(today)
        assert values["cost_use2_nat_1d"] == pytest.approx(1.08)
        assert values["cost_use2_nat_1d_net"] == pytest.approx(1.0)
        assert values["cost_use1_nat_1d"] == 0
        (request,) = bill.requests
        assert request["Filter"] == {"And": [OUR_REGIONS, NAT_ONLY]}
        assert values.keys() <= c.channels().keys()
        c.close()
