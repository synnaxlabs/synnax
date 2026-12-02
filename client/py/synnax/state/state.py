#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Mapping

from synnax import channel
from synnax.exceptions import NotFoundError
from synnax.framer import Frame
from synnax.telem import MultiSeries, SampleValue


class State:
    value: dict[channel.Key, MultiSeries]
    _keys: dict[str, channel.Key]
    _retriever: channel.Retriever | None

    def __init__(
        self,
        keys: Mapping[str, channel.Key],
        retriever: channel.Retriever | None = None,
    ):
        """
        :param keys: The key of each channel that the state reads, keyed by the path
            that a handler gave for it. The state also reads each of these channels by
            its key as text.
        :param retriever: Looks up any other path in the Core the first time the state
            reads it. With none, the state reads only the paths of keys.
        """
        self._keys = {str(k): k for k in keys.values()} | dict(keys)
        self._retriever = retriever
        self.value = {}

    def update(self, frame: Frame) -> None:
        for ch in frame.channels:
            self.value[self._key(ch) if isinstance(ch, str) else ch] = frame[ch]

    def __getitem__(self, ch: channel.Key | str) -> MultiSeries:
        return self.value[self._key(ch) if isinstance(ch, str) else ch]

    def __getattr__(self, name: str) -> MultiSeries:
        # A missing private or special attribute is not a channel. Index the state to
        # read a channel whose name starts with an underscore.
        if name.startswith("_"):
            raise AttributeError(name)
        try:
            return self[name]
        except KeyError as e:
            raise AttributeError(name) from e

    def _key(self, path: str) -> channel.Key:
        key = self._keys.get(path)
        if key is not None:
            return key
        if self._retriever is None:
            raise KeyError(path)
        try:
            key = self._retriever.look_up(path)[0].key
        except NotFoundError as e:
            raise KeyError(path) from e
        self._keys[path] = key
        return key


class Latest:
    _state: State

    def __init__(self, state: State) -> None:
        self._state = state

    def __getitem__(self, ch: channel.Key | str) -> SampleValue:
        return self._state[ch][-1]

    def __getattr__(self, name: str) -> SampleValue:
        try:
            return self[name]
        except KeyError as e:
            raise AttributeError(name) from e
