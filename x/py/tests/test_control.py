#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
from pydantic import BaseModel, ValidationError

from x.control import (
    Authority,
    Concurrency,
    CrudeAuthority,
    Reference,
    State,
    Subject,
    Transfer,
    Update,
)


class TestAuthority:
    def test_absolute_value(self) -> None:
        assert Authority.ABSOLUTE == 255

    def test_default_value(self) -> None:
        assert Authority.DEFAULT == 1

    def test_is_int(self) -> None:
        assert isinstance(Authority.ABSOLUTE, int)

    def test_crude_authority_accepts_int(self) -> None:
        v: CrudeAuthority = 100
        assert v == 100

    def test_pydantic_field(self) -> None:
        """Should validate a pydantic field into an Authority from 0 to 255."""

        class Model(BaseModel):
            authority: Authority

        m = Model.model_validate({"authority": 200})
        assert isinstance(m.authority, Authority)
        assert m.authority == 200
        assert m.model_dump_json() == '{"authority":200}'
        with pytest.raises(ValidationError):
            Model.model_validate({"authority": 256})


class TestConcurrency:
    def test_exclusive(self) -> None:
        assert Concurrency.exclusive.value == 0

    def test_shared(self) -> None:
        assert Concurrency.shared.value == 1


class TestSubject:
    def test_create(self) -> None:
        s = Subject(key="test-key", name="Test")
        assert s.key == "test-key"
        assert s.name == "Test"
        assert s.group == 0
        assert s.source is None
        assert s.owner is None

    def test_with_group(self) -> None:
        s = Subject(key="k", name="n", group=42)
        assert s.group == 42

    def test_with_source_and_owner(self) -> None:
        s = Subject.model_validate(
            {
                "key": "k",
                "name": "n",
                "source": {"type": "schematic", "key": "1"},
                "owner": {"type": "user", "key": "2"},
            }
        )
        assert s.source == Reference(type="schematic", key="1")
        assert s.owner == Reference(type="user", key="2")

    def test_empty_name(self) -> None:
        with pytest.raises(ValidationError):
            Subject(key="k", name="")

    def test_empty_key(self) -> None:
        with pytest.raises(ValidationError):
            Subject(key="", name="n")


class TestState:
    def test_create(self) -> None:
        s = State[str](
            subject=Subject(key="k", name="n"),
            resource="res-1",
            authority=100,
        )
        assert s.authority == 100
        assert s.resource == "res-1"


class TestTransfer:
    def test_empty_transfer(self) -> None:
        t = Transfer[str]()
        assert t.from_ is None
        assert t.to is None

    def test_acquire_transfer(self) -> None:
        state = State[str](
            subject=Subject(key="k", name="n"),
            resource="ch-1",
            authority=255,
        )
        t = Transfer[str](to=state)
        assert t.from_ is None
        assert t.to is not None
        assert t.to.authority == 255


class TestUpdate:
    def test_empty_update(self) -> None:
        u = Update[str](transfers=[])
        assert len(u.transfers) == 0

    def test_with_transfers(self) -> None:
        state = State[str](
            subject=Subject(key="k", name="n"),
            resource="ch-1",
            authority=1,
        )
        t = Transfer[str](to=state)
        u = Update[str](transfers=[t])
        assert len(u.transfers) == 1
