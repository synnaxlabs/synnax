#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterable, Iterator, Mapping, Sequence
from dataclasses import dataclass
from typing import TypeAlias

import synnax.channel.payload as channel
from synnax.channel.retrieve import Retriever
from synnax.exceptions import NotFoundError, ValidationError
from synnax.framer.frame import Frame
from synnax.telem import DataType, Series

UnitParams: TypeAlias = (
    str
    | Mapping[str, str]
    | Mapping[channel.Key, str]
    | Mapping[channel.Key | str, str]
)
"""One unit for every channel of a call, such as "psi", or a mapping of channel to
unit."""

# The unit of a read that gives each sample in the unit that it was recorded in.
_STORED = "stored"
# The key of samples in a unit that the reader named, and that the channel never had.
_NAMED = 65_534
# The key of samples whose unit was lost.
_UNKNOWN = 65_535


def _measures(data_type: DataType) -> bool:
    """Returns whether a unit has a meaning for samples of data_type."""
    return data_type.has_np and data_type not in (DataType.TIMESTAMP, DataType.BOOLEAN)


def _text_of(unit: str) -> str:
    text = unit.strip()
    if text == "":
        raise ValidationError("a unit cannot be empty")
    return text


def _resolve(
    unit: UnitParams,
    lookups: Sequence[channel.Lookup],
    found: Sequence[channel.Payload],
    retriever: Retriever,
) -> str | dict[channel.Key, str]:
    """Returns the one unit of every channel, or the unit of each key that unit names.

    :param lookups: The channels of the call. A string label of unit names one of them
        first, and is read as a label of a record otherwise.
    :param found: The channel of each lookup.
    """
    if isinstance(unit, str):
        return _text_of(unit)
    keys = {ch.key for ch in found}
    labels = [
        label
        if label in lookups or not isinstance(label, str)
        else channel.record_lookup(label)
        for label in unit
    ]
    units: dict[channel.Key, str] = {}
    for label, ch, crude in zip(
        labels, retriever.look_up(labels), unit.values(), strict=True
    ):
        if ch.key not in keys:
            raise ValidationError(
                f"cannot use a unit for channel {label}, which is not in the list of "
                "channels"
            )
        text = _text_of(crude)
        if text == _STORED:
            raise ValidationError(
                f'cannot use the unit "{_STORED}" for channel {label} alone: use it '
                "for all channels"
            )
        units[ch.key] = text
    return units


def units_of_write(
    unit: UnitParams | None,
    lookups: Sequence[channel.Lookup],
    found: Sequence[channel.Payload],
    retriever: Retriever,
) -> dict[channel.Key, str]:
    """Returns the unit of each key that unit names. One unit for every channel leaves
    out the channels that hold no numbers.

    :param lookups: The channels of the write.
    :param found: The channel of each lookup.
    :raises NotFoundError: If unit names a channel that does not exist.
    :raises ValidationError: If unit names a channel that is not in lookups, or if a
        unit is empty.
    """
    if unit is None:
        return {}
    units = _resolve(unit, lookups, found, retriever)
    if isinstance(units, dict):
        return units
    if units == _STORED:
        raise ValidationError(f'cannot write samples in the unit "{_STORED}"')
    return {ch.key: units for ch in found if _measures(ch.data_type)}


@dataclass
class _ChannelUnit:
    # The units that the channel has had, as text.
    texts: dict[channel.UnitKey, str]
    # The unit that the reader gets the samples in, or empty text for none.
    text: str
    # The key that the samples in that unit come with, or None while only the Core knows
    # it.
    key: channel.UnitKey | None


class ReadUnits:
    """The unit that a reader gets each of its channels in. It stays the same for as
    long as it reads the channel.
    """

    _retriever: Retriever
    _chosen: str | dict[channel.Key, str]
    _channels: dict[channel.Key, _ChannelUnit]
    # _unsent holds the channels that no request named the unit of yet.
    _unsent: set[channel.Key]

    def __init__(
        self,
        retriever: Retriever,
        unit: UnitParams | None = None,
        lookups: Sequence[channel.Lookup] = (),
        found: Sequence[channel.Payload] = (),
    ) -> None:
        """
        :param lookups: The channels of the reader when it opens.
        :param found: The channel of each lookup.
        :raises NotFoundError: If unit names a channel that does not exist.
        :raises ValidationError: If unit names a channel that is not in lookups, names
            "stored" for one channel, or if a unit is empty.
        """
        self._retriever = retriever
        self._chosen = {} if unit is None else _resolve(unit, lookups, found, retriever)
        self._channels = {}
        self._unsent = set()

    def update(self, channels: Iterable[channel.Payload]) -> None:
        """Replaces the channels of the reader. A channel that it had keeps its unit."""
        held, self._channels = self._channels, {}
        for ch in channels:
            if ch.key in held:
                self._channels[ch.key] = held[ch.key]
                continue
            chosen = self._chosen
            if isinstance(chosen, dict):
                chosen = chosen.get(ch.key, "")
            texts = ch.units or {}
            if chosen in ("", _STORED):
                unit = _ChannelUnit(texts, ch.unit, ch.unit_key)
            else:
                unit = _ChannelUnit(texts, chosen, None)
            self._channels[ch.key] = unit
            if chosen != "" or len(texts) > 0:
                self._unsent.add(ch.key)
        self._unsent &= self._channels.keys()

    def take(self) -> channel.UnitSelection | None:
        """Returns the units for the next request: those of the channels that no request
        named yet, or None for none. The Core keeps the unit of any other channel, also
        when its label changes.
        """
        if self._chosen == _STORED:
            return channel.UnitSelection(stored=True)
        if len(self._unsent) == 0:
            return None
        selection = channel.UnitSelection()
        for key in self._unsent:
            ch = self._channels[key]
            if ch.key is None:
                selection.texts[key] = ch.text
            else:
                selection.keys[key] = ch.key
        self._unsent = set()
        return selection

    def fix(self, answer: channel.UnitSelection) -> None:
        """Takes the unit that the Core gives each channel in. Only the Core knows which
        unit a text names, since "PSI" and "psi" are one unit.
        """
        for key, unit_key in answer.keys.items():
            if ch := self._channels.get(key):
                ch.key, ch.text = unit_key, ch.texts.get(unit_key, ch.text)
        for key, text in answer.texts.items():
            if ch := self._channels.get(key):
                ch.key, ch.text = _NAMED, text

    def knows(self, frame: Frame) -> bool:
        """Returns False when learn blocks on the Core for frame."""
        return len(self._missing(frame)) == 0

    def learn(self, frame: Frame) -> None:
        """Asks the Core for the unit of the samples in frame that are in one that the
        reader does not know. A writer can add a unit to a channel at any time. Can
        run in a thread.
        """
        for key, missing in self._missing(frame).items():
            units: dict[channel.UnitKey, str] | None = None
            try:
                units = self._retriever.look_up(key)[0].units
            except NotFoundError:
                # The samples of a channel that was deleted since can still arrive.
                pass
            if ch := self._channels.get(key):
                # A label that changed since the open does not change the unit of the
                # reader.
                ch.texts = {**missing, **(units or {}), **ch.texts}

    def _missing(self, frame: Frame) -> dict[channel.Key, dict[channel.UnitKey, str]]:
        """Returns each unit of the samples in frame that the reader does not know, with
        empty text, by channel.
        """
        missing: dict[channel.Key, dict[channel.UnitKey, str]] = {}
        for key, ch, series in self._read(frame):
            if 0 < series.unit_key < _NAMED and series.unit_key not in ch.texts:
                missing.setdefault(key, {})[series.unit_key] = ""
        return missing

    def label(self, frame: Frame) -> None:
        """Gives each series of a frame with keys its unit, and marks each one that did
        not convert to the unit of the reader.
        """
        for _, ch, series in self._read(frame):
            if series.unit_key == _UNKNOWN or not _measures(series.data_type):
                continue
            named = series.unit_key == _NAMED
            text = ch.text if named else ch.texts.get(series.unit_key, "")
            if text == "":
                continue
            series.unit = text
            if self._chosen == _STORED or ch.text == "" or ch.key is None:
                continue
            if series.unit_key != ch.key:
                series.target_unit = ch.text

    def _read(self, frame: Frame) -> Iterator[tuple[channel.Key, _ChannelUnit, Series]]:
        """Yields each series of frame that can have a unit, and its channel."""
        for key, series in frame.items():
            if not isinstance(key, channel.Key):
                continue
            ch = self._channels.get(key)
            if ch is not None and (series.unit_key != 0 or ch.text or ch.texts):
                yield key, ch, series
