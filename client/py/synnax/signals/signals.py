#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass

from synnax import channel, framer
from synnax.state import Latest, State
from x.params import deprecate_positional


@dataclass
class _Handler:
    channels: set[channel.Key]
    filter: Callable[[Latest], bool]
    f: Callable[[Latest], None]


class Registry:
    _handlers: list[_Handler]
    _channels: list[channel.Key]
    _keys: dict[str, channel.Key]
    # _missing holds the paths that handlers read and the Core found no channel at,
    # until the stream's channels change.
    _missing: set[str]
    _frame_client: framer.Client
    _channel_retriever: channel.Retriever

    def __init__(self, *, frame_client: framer.Client, channels: channel.Retriever):
        self._handlers = []
        self._channels = []
        self._keys = {}
        self._missing = set()
        self._frame_client = frame_client
        self._channel_retriever = channels

    @deprecate_positional("filter_f")
    def on(
        self,
        channels: channel.Params,
        *,
        filter_f: Callable[[Latest], bool],
    ) -> Callable[[Callable[[Latest], None]], Callable[[Latest], None]]:
        """Registers the decorated function to run when filter_f passes.

        filter_f runs on each frame that holds one of the channels, once every channel
        has a value.

        :param channels: The channels the handler reads.
        :param filter_f: Returns true when the handler should run.
        :returns: A decorator that returns the function unchanged.
        """
        refs = channel.lookups(channels)
        keys = {r for r in refs if not isinstance(r, str)}
        self._keys.update({str(k): k for k in keys})
        paths = [r for r in refs if isinstance(r, str)]
        if len(paths) > 0:
            found = self._channel_retriever.look_up_found(paths)
            self._keys.update({str(p): ch.key for p, ch in found.items()})
            keys.update(ch.key for ch in found.values())
        self._channels.extend(keys)
        self._missing.clear()

        def decorator(
            f: Callable[[Latest], None],
        ) -> Callable[[Latest], None]:
            self._handlers.append(_Handler(channels=keys, filter=filter_f, f=f))
            return f

        return decorator

    async def process(self) -> None:
        """Streams the registered channels and runs handlers until cancelled. Closes the
        streamer on exit.
        """
        state = State(self._keys, self._channel_retriever, self._missing)
        async with await self._frame_client.open_async_streamer(
            self._channels
        ) as streamer:
            async for frame in streamer:
                state.update(frame)
                latest = Latest(state)
                for h in self._handlers:
                    if (
                        any(key in frame for key in h.channels)
                        and h.channels.issubset(state.value)
                        and h.filter(latest)
                    ):
                        h.f(latest)
