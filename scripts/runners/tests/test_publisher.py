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

from conftest import Client, Writer
from publisher import ANCHOR, Publisher, Stamped, on_change

NOW = sy.TimeStamp.now()


class Core(Client):
    """Records the channels and the options of every writer that opens."""

    def __init__(self) -> None:
        super().__init__()
        self.opened: list[tuple[object, object]] = []

    def open_writer(
        self, start: sy.TimeStamp, *args: object, **kwargs: object
    ) -> Writer:
        self.opened.append((args[0], kwargs["auto_index"]))
        return super().open_writer(start, *args, **kwargs)


@pytest.fixture
def core() -> Core:
    return Core()


def publisher(core: Core, *, auto_index: bool = False) -> Publisher:
    return Publisher(
        client=core,
        name="p",
        channels=["a"] if auto_index else [],
        report=lambda *_: None,
        auto_index=auto_index,
    )


class TestPublisher:
    """Tests for writing samples with their times."""

    def test_should_write_each_group_with_its_own_times(self, core: Core) -> None:
        p = publisher(core)
        p.retarget_timed({"t": ["a", "b"], "u": ["c"]})
        # After the start of the writer, which opens during the test.
        now = sy.TimeStamp.now() + sy.TimeSpan.MINUTE
        steps = [now, now + ANCHOR]
        assert p.write_stamped(
            [
                Stamped("t", at=now, values={"a": 1, "b": 2}),
                Stamped("u", at=steps, values={"c": [3, 4]}),
            ]
        )
        assert core.opened == [(["t", "a", "b", "u", "c"], False)]
        assert core.frames == [{"t": now, "a": 1, "b": 2, "u": steps, "c": [3, 4]}]

    def test_should_leave_out_a_group_without_channels(self, core: Core) -> None:
        p = publisher(core)
        p.retarget_timed({"t": ["a"], "u": []})
        p.open()
        assert core.opened == [(["t", "a"], False)]

    def test_should_let_the_core_stamp_an_auto_indexed_write(self, core: Core) -> None:
        assert publisher(core, auto_index=True).write({"a": 1})
        assert core.opened == [(["a"], True)]
        assert core.frames == [{"a": 1}]


class TestOnChange:
    """Tests for the samples of a change."""

    def test_should_give_nothing_without_a_change(self) -> None:
        assert on_change("t", last={"a": 1}, current={"a": 1}, now=NOW) == []

    def test_should_give_one_sample_the_first_time(self) -> None:
        assert on_change("t", last={}, current={"a": 1}, now=NOW) == [
            Stamped("t", at=NOW, values={"a": 1})
        ]

    def test_should_step_from_the_last_value(self) -> None:
        change = on_change("t", last={"a": 1}, current={"a": 2, "b": 3}, now=NOW)
        assert change == [
            Stamped("t", at=[NOW - ANCHOR, NOW], values={"a": [1, 2], "b": [3, 3]})
        ]
