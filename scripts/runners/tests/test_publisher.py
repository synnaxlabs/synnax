#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


"""Specs for how the runner scripts store the times of samples: channels that share
their times are on one index channel."""

import pytest
import synnax as sy

from common import Channels
from conftest import Client, Writer
from publisher import ANCHOR, Publisher, Stamped, on_change

NOW = sy.TimeStamp.now() + sy.TimeSpan.MINUTE
FLOAT = sy.DataType.FLOAT32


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


def publisher(core: Core, *, arrival_timed: bool = False) -> Publisher:
    return Publisher(
        client=core,
        name="p",
        channels=["a"] if arrival_timed else [],
        report=lambda *_: None,
        arrival_timed=arrival_timed,
    )


class TestTimed:
    """Tests for creating channels that share their times."""

    def test_should_create_the_channels_on_one_index(self, core: Core) -> None:
        channels = Channels(client=core, enabled=True)
        channels.timed("t", channels={"a": FLOAT, "b": FLOAT})
        stored = core.channels.stored
        assert stored["t"].is_index
        assert stored["t"].data_type == sy.DataType.TIMESTAMP
        assert [stored[n].index for n in ("a", "b")] == [stored["t"].key] * 2

    def test_should_keep_the_stored_index_for_a_new_channel(self, core: Core) -> None:
        Channels(client=core, enabled=True).timed("t", channels={"a": FLOAT})
        key = core.channels.stored["t"].key
        Channels(client=core, enabled=True).timed("t", channels={"b": FLOAT})
        assert core.channels.stored["t"].key == key
        assert core.channels.stored["b"].index == key

    def test_should_create_nothing_without_channels(self, core: Core) -> None:
        Channels(client=core, enabled=True).timed("t", channels={})
        assert core.channels.stored == {}

    def test_should_create_nothing_while_disabled(self, core: Core) -> None:
        Channels(client=core, enabled=False).timed("t", channels={"a": FLOAT})
        assert core.channels.stored == {}


class TestPublisher:
    """Tests for writing samples with their times."""

    def test_should_write_each_group_with_its_own_times(self, core: Core) -> None:
        p = publisher(core)
        p.retarget_timed({"t": ["a", "b"], "u": ["c"]})
        steps = [NOW, NOW + ANCHOR]
        assert p.write_stamped(
            [
                Stamped("t", at=NOW, values={"a": 1, "b": 2}),
                Stamped("u", at=steps, values={"c": [3, 4]}),
            ]
        )
        assert core.opened == [(["t", "a", "b", "u", "c"], False)]
        assert core.frames == [{"t": NOW, "a": 1, "b": 2, "u": steps, "c": [3, 4]}]

    def test_should_leave_out_a_group_without_channels(self, core: Core) -> None:
        p = publisher(core)
        p.retarget_timed({"t": ["a"], "u": []})
        p.open()
        assert core.opened == [(["t", "a"], False)]

    def test_should_let_the_core_stamp_an_arrival_timed_write(self, core: Core) -> None:
        assert publisher(core, arrival_timed=True).write({"a": 1})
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
