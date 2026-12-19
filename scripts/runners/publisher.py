#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""A writer that owns its own lifetime, so callers never hold a closed one."""

from collections.abc import Callable

import synnax as sy

from common import PUBLISH_AUTHORITY, Writer, Writes, close_quietly, warn

# Callers stamp their samples just before the writer opens, so it starts far enough
# back that those samples still land strictly after it.
OPEN_LEEWAY = 100 * sy.TimeSpan.MILLISECOND
# A change carries the previous value this far ahead of the new one, so plots step.
ANCHOR = sy.TimeSpan.MILLISECOND


def on_change[V](
    *, last: dict[str, V], current: dict[str, V], now: sy.TimeStamp
) -> dict[str, object] | None:
    """The frame for a change, None without one. The first is one sample per channel,
    later ones [previous, current] at [now - ANCHOR, now]."""
    if current == last:
        return None
    if not last:
        return {"time": now, **current}
    return {
        "time": [now - ANCHOR, now],
        **{c: [last.get(c, v), v] for c, v in current.items()},
    }


class Publisher:
    """Owns the writer for a set of channels, opening it on first use and reopening it
    on the next write after a failure, so callers never hold a closed one. A failed
    write reports and returns False rather than raising."""

    def __init__(
        self,
        *,
        client: Writes,
        name: str,
        channels: list[str],
        authority: sy.Authority = PUBLISH_AUTHORITY,
        report: Callable[[str, Exception], None] = warn,
        arrival_timed: bool = False,
    ) -> None:
        self.client = client
        self.name = name
        self.channels = channels
        self.authority = authority
        self.report = report
        # With arrival_timed the Core stamps each write as it arrives, so the caller
        # writes values only and cannot land a sample before the writer's start.
        self.arrival_timed = arrival_timed
        self.writer: Writer | None = None

    def retarget(self, channels: list[str]) -> None:
        """Moves to a different set of channels, reopening on the next write."""
        if channels != self.channels:
            self.channels = channels
            self.close()

    def open(self) -> bool:
        """Opens ahead of the first write, to hold control while idle."""
        return self.write()

    def write(self, *frames: dict, authority: sy.Authority | None = None) -> bool:
        """Writes each frame in order, raising authority for the writes themselves when
        one is given so control is held no longer than they take. No frame opens
        without writing. A frame holds one "time", so channels with their own times go
        in frames of their own."""
        if not self.channels:
            return False
        try:
            if self.writer is None:
                self.writer = self.client.open_writer(
                    sy.TimeStamp.now() - OPEN_LEEWAY,
                    self.channels,
                    authorities=self.authority,
                    name=self.name,
                    arrival_timed=self.arrival_timed,
                )
            if not frames:
                return True
            if authority is not None:
                self.writer.set_authority(authority)
            for frame in frames:
                self.writer.write(frame)
            if authority is not None:
                self.writer.set_authority(self.authority)
            return True
        except Exception as e:
            self.report(self.name, e)
            self.close()
            return False

    def close(self) -> None:
        close_quietly(self.writer)
        self.writer = None
