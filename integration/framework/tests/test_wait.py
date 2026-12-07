#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterator
from types import SimpleNamespace

import pytest

import synnax as sy
from framework import wait

SINCE = sy.TimeStamp(1000)
OLD = sy.TimeStamp(999)
NEW = sy.TimeStamp(1001)
TIMEOUT = 0.5


def status(time: sy.TimeStamp, variant: str = "success") -> SimpleNamespace:
    return SimpleNamespace(time=time, variant=variant)


class Racks:
    def __init__(self, polls: Iterator[list[SimpleNamespace]]) -> None:
        self._polls = polls
        self.calls: list[tuple[object, dict[str, object]]] = []

    def retrieve(self, key: object = None, **kwargs: object) -> object:
        self.calls.append((key, kwargs))
        racks = next(self._polls)
        return racks[0] if key is not None else racks


class Tasks:
    def __init__(self, polls: Iterator[SimpleNamespace | None]) -> None:
        self._polls = polls

    def retrieve(self, key: int, *, include_status: bool) -> SimpleNamespace:
        assert include_status
        return SimpleNamespace(status=next(self._polls))


def repeat[T](*items: T) -> Iterator[T]:
    """Yields items, then the last one for good."""
    yield from items
    while True:
        yield items[-1]


class TestRack:
    def test_should_return_the_first_rack_with_a_new_passing_status(self) -> None:
        stale = SimpleNamespace(key=1, status=status(OLD))
        warned = SimpleNamespace(key=2, status=status(NEW, "warning"))
        running = SimpleNamespace(key=3, status=status(NEW))
        racks = Racks(repeat([stale, warned], [stale, warned, running]))
        client = SimpleNamespace(racks=racks)
        got = wait.rack(
            client,
            lambda s: s.variant == "success",
            since=SINCE,
            timeout=TIMEOUT,
        )
        assert got is running
        assert racks.calls[0] == (None, {"embedded": False, "include_status": True})

    def test_should_retrieve_the_rack_with_the_key(self) -> None:
        racks = Racks(repeat([SimpleNamespace(key=7, status=status(NEW))]))
        client = SimpleNamespace(racks=racks)
        got = wait.rack(client, lambda _: True, since=SINCE, timeout=TIMEOUT, key=7)
        assert got.key == 7
        assert racks.calls[0] == (7, {"include_status": True})

    def test_should_raise_with_the_last_statuses_on_timeout(self) -> None:
        racks = Racks(repeat([SimpleNamespace(key=1, status=status(OLD))]))
        with pytest.raises(TimeoutError, match="no rack status after"):
            wait.rack(
                SimpleNamespace(racks=racks),
                lambda _: True,
                since=SINCE,
                timeout=0.2,
            )


class TestTask:
    def test_should_return_a_new_passing_status(self) -> None:
        fresh = status(NEW)
        tasks = Tasks(repeat(None, status(OLD), status(NEW, "error"), fresh))
        got = wait.task(
            SimpleNamespace(tasks=tasks),
            5,
            lambda s: s.variant == "success",
            since=SINCE,
            timeout=TIMEOUT,
        )
        assert got is fresh

    def test_should_raise_with_the_last_status_on_timeout(self) -> None:
        tasks = Tasks(repeat(status(OLD)))
        with pytest.raises(TimeoutError, match="no status of task 5 after"):
            wait.task(
                SimpleNamespace(tasks=tasks),
                5,
                lambda _: True,
                since=SINCE,
                timeout=0.2,
            )


class TestSamples:
    def test_should_return_the_count_once_it_reaches_count(self) -> None:
        counts = repeat(1, 2, 4)
        reads: list[tuple[sy.TimeRange, str]] = []

        def read(tr: sy.TimeRange, channel: str) -> list[int]:
            reads.append((tr, channel))
            return [0] * next(counts)

        got = wait.samples(
            SimpleNamespace(read=read), "count", 3, since=SINCE, timeout=TIMEOUT
        )
        assert got == 4
        assert reads[0][0].start == SINCE
        assert reads[0][1] == "count"

    def test_should_raise_with_the_count_on_timeout(self) -> None:
        client = SimpleNamespace(read=lambda tr, channel: [0])
        with pytest.raises(TimeoutError, match="1 of 3 samples of count"):
            wait.samples(client, "count", 3, since=SINCE, timeout=0.2)
