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
from synnax.framer import Frame
from synnax.telem import MultiSeries, SampleValue


class State:
    value: dict[channel.Key, MultiSeries]
    _keys: dict[str, channel.Key]

    def __init__(self, keys: Mapping[str, channel.Key]):
        """
        :param keys: The key of each channel that the state reads by a path, keyed by
            that path as the caller gave it.
        """
        self._keys = dict(keys)
        self.value = {}

    def update(self, frame: Frame) -> None:
        for ch in frame.channels:
            self.value[self._keys[ch] if isinstance(ch, str) else ch] = frame[ch]

    def __getitem__(self, ch: channel.Key | str) -> MultiSeries:
        return self.value[self._keys[ch] if isinstance(ch, str) else ch]

    def __getattr__(self, name: str) -> MultiSeries:
        try:
            return self[name]
        except KeyError as e:
            raise AttributeError(name) from e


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
