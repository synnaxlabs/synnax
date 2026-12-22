#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable, Set
from contextlib import suppress
from threading import Thread
from typing import Any, override

import synnax.channel.payload as channel
from synnax.exceptions import AccessDenied


class ClockAccess:
    """Tells a time that the caller may not read from one that a frame lacks for
    another reason, such as a stamp that comes in a later frame.

    It asks the Core at most once for each clock, so a stream whose stamps come late
    waits for one answer and no more.
    """

    _read: Callable[[channel.Key], None] | None
    _blocking: bool
    # _asked holds the clocks that need no question: the Core answered for them, or the
    # caller reads them as channels.
    _asked: set[int]
    # _started holds the clocks that a thread asks for.
    _started: set[int]
    _denied: set[int]

    def __init__(
        self,
        read: Callable[[channel.Key], None],
        *,
        readable: Set[channel.Key],
        blocking: bool = True,
    ) -> None:
        """
        :param read: Asks the Core to read a clock, and raises AccessDenied when the
            caller may not.
        :param readable: The channels that the caller reads.
        :param blocking: Whether denied may wait for the Core. An event loop may not.
        """
        self._read = read
        self._blocking = blocking
        self._asked = set(readable)
        self._started = set()
        self._denied = set()

    def unasked(self, clocks: Set[int]) -> Set[int]:
        """Returns the clocks that the Core has not answered for."""
        return clocks - self._asked

    def ask(self, clock: channel.Key) -> None:
        """Asks the Core whether the caller may read the clock. Blocks on the Core the
        first time it gets a clock.
        """
        if clock in self._asked or self._read is None:
            return
        # Only a refusal explains the missing time.
        with suppress(Exception):
            try:
                self._read(clock)
            except AccessDenied:
                self._denied.add(clock)
        # Marked after the answer, so that no other thread misses a refusal.
        self._asked.add(clock)

    def denied(self, clock: channel.Key) -> bool:
        """Returns whether the Core refuses the caller a read of the clock. When it may
        not block, the first call for a clock starts the question and does not wait for
        the answer.
        """
        if self._blocking:
            self.ask(clock)
        elif clock not in self._started and clock not in self._asked:
            self._started.add(clock)
            Thread(target=self.ask, args=(clock,), daemon=True).start()
        return clock in self._denied

    @override
    def __getstate__(self) -> dict[str, Any]:
        # The connection cannot leave the process that opened it.
        return {**self.__dict__, "_read": None}
