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
from dataclasses import dataclass, field

from synnax import channel, framer, project as project_
from synnax.state import Latest, State
from x.params import deprecate_positional


@dataclass
class _Paths:
    """The answers of the Core for the paths that the handlers of one project read."""

    retriever: channel.Retriever
    keys: dict[str, channel.Key] = field(default_factory=dict)
    # missing holds the paths that the Core found no channel at, until the stream's
    # channels change.
    missing: set[str] = field(default_factory=set)


@dataclass
class _Handler:
    channels: set[channel.Key]
    paths: _Paths
    filter: Callable[[Latest], bool]
    f: Callable[[Latest], None]


class Registry:
    _handlers: list[_Handler]
    _channels: list[channel.Key]
    # _paths holds the paths of each project, and under None those of the handlers with
    # no project.
    _paths: dict[project_.Key | None, _Paths]
    _frame_client: framer.Client
    _channel_retriever: channel.Retriever

    def __init__(self, *, frame_client: framer.Client, channels: channel.Retriever):
        self._handlers = []
        self._channels = []
        self._paths = {}
        self._frame_client = frame_client
        self._channel_retriever = channels

    @deprecate_positional("filter_f")
    def on(
        self,
        channels: channel.Params,
        *,
        filter_f: Callable[[Latest], bool],
        project: project_.Lookup | None = None,
    ) -> Callable[[Callable[[Latest], None]], Callable[[Latest], None]]:
        """Registers the decorated function to run when filter_f passes.

        filter_f runs on each frame that holds samples of one of the channels, once
        every channel has a value.

        :param channels: The channels the handler reads.
        :param filter_f: Returns true when the handler should run.
        :param project: The project to read each path in, as ``channels.retrieve`` does:
            the paths of channels, and those that filter_f and the function read.
        :returns: A decorator that returns the function unchanged.
        :raises NotFoundError: If the project does not exist.
        :raises MultipleFoundError: If several projects hold a channel at a path of
            channels, and no project is given.
        """
        retriever = self._channel_retriever.in_project(project)
        known = self._paths.setdefault(retriever.project_key(), _Paths(retriever))
        refs = channel.lookups(channels)
        keys = {r for r in refs if not isinstance(r, str)}
        paths = [r for r in refs if isinstance(r, str)]
        if len(paths) > 0:
            found = known.retriever.look_up_found(paths)
            known.keys.update({str(p): ch.key for p, ch in found.items()})
            keys.update(ch.key for ch in found.values())
        self._channels.extend(keys)
        for p in self._paths.values():
            p.missing.clear()

        def decorator(
            f: Callable[[Latest], None],
        ) -> Callable[[Latest], None]:
            self._handlers.append(
                _Handler(channels=keys, paths=known, filter=filter_f, f=f)
            )
            return f

        return decorator

    async def process(self) -> None:
        """Streams the registered channels and runs handlers until cancelled. Closes the
        streamer on exit.
        """
        state = State({})
        async with await self._frame_client.open_async_streamer(
            self._channels
        ) as streamer:
            async for frame in streamer:
                state.update(frame)
                for h in self._handlers:
                    known = h.paths
                    latest = Latest(
                        State(known.keys, known.retriever, known.missing, state.value)
                    )
                    if (
                        any(key in frame and len(frame[key]) > 0 for key in h.channels)
                        and h.channels.issubset(state.value)
                        and h.filter(latest)
                    ):
                        h.f(latest)
