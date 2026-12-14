#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import re
from typing import Annotated, Literal
from uuid import UUID, uuid4

import pytest
from pydantic import AfterValidator, BaseModel, BeforeValidator, ValidationError

from x import telem, validate


class Item(BaseModel):
    channel: int


class Holder(BaseModel):
    node: Annotated[str, AfterValidator(validate.max_bytes(4))] = ""
    items: Annotated[list[Item], AfterValidator(validate.unique("channel"))] = []


class Point(BaseModel):
    x: float


class Table(BaseModel):
    points: Annotated[list[Point], AfterValidator(validate.increasing("x"))] = []
    coeffs: Annotated[list[float], AfterValidator(validate.increasing())] = []


class UUIDHolder(BaseModel):
    owner: Annotated[UUID, AfterValidator(validate.non_nil_uuid)]


Tag = Literal["a", "b"]


class Tagged(BaseModel):
    tags: Annotated[list[Tag], BeforeValidator(validate.drop_unknown(Tag))] = []


class TestDropUnknown:
    def test_keeps_members(self) -> None:
        """Should keep each member of the enum."""
        assert Tagged(tags=["a", "b"]).tags == ["a", "b"]

    def test_drops_unknown(self) -> None:
        """Should drop a string that no member has."""
        assert Tagged.model_validate({"tags": ["a", "c", "b"]}).tags == ["a", "b"]

    def test_refuses_non_string(self) -> None:
        """Should still refuse an item that is not a string."""
        with pytest.raises(ValidationError):
            Tagged.model_validate({"tags": ["a", 1]})


class TestMaxBytes:
    @pytest.mark.parametrize("value", ["abcd", "éé", "😀"])
    def test_accepts_four_bytes(self, value: str) -> None:
        """Should accept a string of 4 UTF-8 bytes."""
        assert Holder(node=value).node == value

    @pytest.mark.parametrize("value", ["abcde", "ééé"])
    def test_rejects_more_bytes(self, value: str) -> None:
        """Should refuse a string of more than 4 UTF-8 bytes."""
        with pytest.raises(ValidationError, match="must be at most 4 bytes long"):
            Holder(node=value)


class TestUnique:
    def test_accepts_distinct_keys(self) -> None:
        """Should accept items whose keys differ."""
        items = [Item(channel=1), Item(channel=2)]
        assert Holder(items=items).items == items

    def test_rejects_shared_keys(self) -> None:
        """Should name each item whose key an earlier item holds."""
        items = [Item(channel=1), Item(channel=2), Item(channel=1), Item(channel=2)]
        with pytest.raises(
            ValidationError, match=re.escape("2.channel, 3.channel: must be unique")
        ):
            Holder(items=items)


class TestIncreasing:
    def test_accepts_increasing_items(self) -> None:
        """Should accept items that strictly increase."""
        table = Table(points=[Point(x=1), Point(x=2)], coeffs=[1, 2])
        assert [p.x for p in table.points] == [1, 2]

    def test_rejects_items_that_do_not_increase(self) -> None:
        """Should name each item that does not increase on the one before."""
        points = [Point(x=1), Point(x=1), Point(x=3), Point(x=0)]
        with pytest.raises(
            ValidationError,
            match=re.escape("1.x, 3.x: must be greater than the item before it"),
        ):
            Table(points=points)

    def test_names_the_index_without_a_key(self) -> None:
        """Should name the item by its index when no key is given."""
        with pytest.raises(ValidationError, match=re.escape("1: must be greater")):
            Table(coeffs=[2, 1])


class TestMultipleOf:
    def test_accepts_a_multiple(self) -> None:
        """Should accept a TimeSpan that is a whole number of milliseconds."""
        span = telem.TimeSpan.SECOND
        assert validate.multiple_of(1_000_000)(span) == span

    def test_rejects_a_remainder(self) -> None:
        """Should refuse a TimeSpan with a remainder below the step."""
        with pytest.raises(ValueError, match="must be a multiple of 1000000"):
            validate.multiple_of(1_000_000)(telem.TimeSpan(1_500))


class TestNonNilUUID:
    def test_accepts_a_uuid(self) -> None:
        """Should accept a UUID that is not nil."""
        key = uuid4()
        assert UUIDHolder(owner=key).owner == key

    def test_rejects_the_nil_uuid(self) -> None:
        """Should refuse the nil UUID."""
        with pytest.raises(ValidationError, match="must be non-zero"):
            UUIDHolder(owner=UUID(int=0))
