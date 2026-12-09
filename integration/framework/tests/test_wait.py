#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import uuid
from collections.abc import Iterator
from types import SimpleNamespace
from typing import Any

import pytest
import urllib3
import urllib3.exceptions
import websockets.exceptions

import freighter
import synnax as sy
from framework import wait

SINCE = sy.TimeStamp(1000)
OLD = sy.TimeStamp(999)
NEW = sy.TimeStamp(1001)
TIMEOUT = 0.5
TASK = uuid.UUID(int=5)


class Clock:
    """A clock whose sleep moves its time on at once."""

    def __init__(self) -> None:
        self.time = 0

    def now(self) -> int:
        return self.time

    def sleep(self, span: int) -> None:
        self.time += span


def status(time: sy.TimeStamp, variant: str = "success") -> Any:
    return SimpleNamespace(time=time, variant=variant)


def fake(**fields: object) -> Any:
    """A client with only fields."""
    return SimpleNamespace(**fields)


class Racks:
    def __init__(self, polls: Iterator[list[SimpleNamespace]]) -> None:
        self._polls = polls
        self.calls: list[tuple[object, dict[str, object]]] = []

    def retrieve(self, key: object = None, **kwargs: object) -> object:
        self.calls.append((key, kwargs))
        racks = next(self._polls)
        return racks[0] if key is not None else racks


class Tasks:
    """Returns each status that polls yields, and raises each error."""

    def __init__(self, polls: Iterator[Any]) -> None:
        self._polls = polls

    def retrieve(self, key: uuid.UUID, *, include_status: bool) -> SimpleNamespace:
        assert include_status
        item = next(self._polls)
        if isinstance(item, Exception):
            raise item
        return SimpleNamespace(status=item)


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
        client = fake(racks=racks)
        got = wait.rack(
            client,
            lambda s: s.variant == "success",
            since=SINCE,
            timeout=TIMEOUT,
            clock=Clock(),
        )
        assert got.key == 3
        assert racks.calls[0] == (None, {"embedded": False, "include_status": True})

    def test_should_retrieve_the_rack_with_the_key(self) -> None:
        racks = Racks(repeat([SimpleNamespace(key=7, status=status(NEW))]))
        client = fake(racks=racks)
        got = wait.rack(
            client, lambda _: True, since=SINCE, timeout=TIMEOUT, clock=Clock(), key=7
        )
        assert got.key == 7
        assert racks.calls[0] == (7, {"include_status": True})

    def test_should_raise_with_the_last_statuses_on_timeout(self) -> None:
        racks = Racks(repeat([SimpleNamespace(key=1, status=status(OLD))]))
        with pytest.raises(TimeoutError, match="no rack status after"):
            wait.rack(
                fake(racks=racks),
                lambda _: True,
                since=SINCE,
                timeout=0.2,
                clock=Clock(),
            )

    def test_should_not_count_a_status_at_since(self) -> None:
        racks = Racks(repeat([SimpleNamespace(key=1, status=status(SINCE))]))
        with pytest.raises(TimeoutError):
            wait.rack(
                fake(racks=racks),
                lambda _: True,
                since=SINCE,
                timeout=TIMEOUT,
                clock=Clock(),
            )


class TestTask:
    def test_should_return_a_new_passing_status(self) -> None:
        fresh = status(NEW)
        tasks = Tasks(repeat(None, status(OLD), status(NEW, "error"), fresh))
        got = wait.task(
            fake(tasks=tasks),
            TASK,
            lambda s: s.variant == "success",
            since=SINCE,
            timeout=TIMEOUT,
            clock=Clock(),
        )
        assert got is fresh

    def test_should_raise_with_the_last_status_on_timeout(self) -> None:
        tasks = Tasks(repeat(status(OLD)))
        with pytest.raises(TimeoutError, match=f"no status of task {TASK} after"):
            wait.task(
                fake(tasks=tasks),
                TASK,
                lambda _: True,
                since=SINCE,
                timeout=0.2,
                clock=Clock(),
            )


OUTAGE_ERRORS = [
    ConnectionError("refused"),
    TimeoutError("connect timed out"),
    freighter.Interrupted(),
    freighter.StreamClosed(),
    freighter.Timeout(),
    freighter.Unreachable(target="core", message="down"),
    urllib3.exceptions.ProtocolError("Connection broken"),
    urllib3.exceptions.ReadTimeoutError(
        urllib3.HTTPConnectionPool("localhost"), "/", "read timed out"
    ),
    websockets.exceptions.ConnectionClosedError(None, None),
    websockets.exceptions.InvalidMessage("bad handshake"),
]


def reads(*items: Any) -> Any:
    """Returns a read that yields each count of items as samples and raises each
    error."""
    polls = repeat(*items)

    def read(tr: sy.TimeRange, channel: str) -> list[int]:
        item = next(polls)
        if isinstance(item, Exception):
            raise item
        return [0] * item

    return read


class TestSince:
    def test_should_not_count_a_task_status_at_since(self) -> None:
        with pytest.raises(TimeoutError):
            wait.task(
                fake(tasks=Tasks(repeat(status(SINCE)))),
                TASK,
                lambda _: True,
                since=SINCE,
                timeout=TIMEOUT,
                clock=Clock(),
            )

    def test_should_count_samples_from_since(self) -> None:
        ranges: list[sy.TimeRange] = []

        def read(tr: sy.TimeRange, channel: str) -> list[int]:
            ranges.append(tr)
            return [0]

        wait.samples(
            fake(read=read), "count", 1, since=SINCE, timeout=TIMEOUT, clock=Clock()
        )
        assert ranges[0].start == SINCE


class TestErrors:
    @pytest.mark.parametrize("error", OUTAGE_ERRORS, ids=lambda e: type(e).__name__)
    def test_should_retry_an_outage_error(self, error: Exception) -> None:
        got = wait.samples(
            fake(read=reads(error, 3)),
            "count",
            3,
            since=SINCE,
            timeout=TIMEOUT,
            clock=Clock(),
        )
        assert got == 3

    def test_should_retry_an_outage_error_of_a_status(self) -> None:
        fresh = status(NEW)
        tasks = Tasks(repeat(ConnectionError("refused"), fresh))
        got = wait.task(
            fake(tasks=tasks),
            TASK,
            lambda _: True,
            since=SINCE,
            timeout=TIMEOUT,
            clock=Clock(),
        )
        assert got is fresh

    def test_should_raise_from_the_last_outage_error_on_timeout(self) -> None:
        error = freighter.Unreachable(target="core", message="down")
        with pytest.raises(TimeoutError, match="0 of 3 samples") as raised:
            wait.samples(
                fake(read=reads(ConnectionError("refused"), error)),
                "count",
                3,
                since=SINCE,
                timeout=TIMEOUT,
                clock=Clock(),
            )
        assert raised.value.__cause__ is error

    @pytest.mark.parametrize(
        "error",
        [
            sy.NotFoundError("no channel named count"),
            sy.ValidationError("bad key"),
            TypeError("bug"),
        ],
        ids=lambda e: type(e).__name__,
    )
    def test_should_raise_any_other_error_at_once(self, error: Exception) -> None:
        clock = Clock()
        with pytest.raises(type(error)):
            wait.samples(
                fake(read=reads(error)),
                "count",
                3,
                since=SINCE,
                timeout=TIMEOUT,
                clock=clock,
            )
        assert clock.time == 0


class TestSamples:
    def test_should_return_the_count_once_it_reaches_count(self) -> None:
        counts = repeat(1, 2, 4)
        reads: list[tuple[sy.TimeRange, str]] = []

        def read(tr: sy.TimeRange, channel: str) -> list[int]:
            reads.append((tr, channel))
            return [0] * next(counts)

        got = wait.samples(
            fake(read=read), "count", 3, since=SINCE, timeout=TIMEOUT, clock=Clock()
        )
        assert got == 4
        assert reads[0][0].start == SINCE
        assert reads[0][1] == "count"

    def test_should_raise_with_the_count_on_timeout(self) -> None:
        client = fake(read=lambda tr, channel: [0])
        with pytest.raises(TimeoutError, match="1 of 3 samples of count"):
            wait.samples(client, "count", 3, since=SINCE, timeout=0.2, clock=Clock())
