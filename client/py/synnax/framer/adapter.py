#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import asyncio
import warnings
from collections import Counter
from collections.abc import Callable, Iterable, Mapping, Sequence
from dataclasses import dataclass
from itertools import chain
from typing import Any
from uuid import uuid4

import numpy as np

import synnax.channel.payload as channel
from synnax.channel.retrieve import Retriever
from synnax.exceptions import NotFoundError, PathError, ValidationError
from synnax.framer.clock_access import ClockAccess
from synnax.framer.codec import Codec
from synnax.framer.frame import (
    CrudeFrame,
    Frame,
    FramePayload,
    K,
    check_no_missing,
    columns_of,
    datetime_index_of,
    is_dataframe,
)
from synnax.telem import (
    CrudeSeries,
    DataType,
    LimitReduction,
    MultiSeries,
    Reduction,
    Series,
)
from x.telem import JSON_SAMPLE_TYPES, is_crude_series


@dataclass(frozen=True, kw_only=True)
class ReadChannels:
    """The channels that a ReadFrameAdapter retrieved for an update."""

    lookups: list[channel.Lookup]
    # The channel of each lookup, in order.
    found: list[channel.Payload]
    # The distinct channels to read, with the indexes that the adapter adds.
    fetched: list[channel.Payload]


# The keys below this one belong to channels that no node leases, such as a calculation.
_FIRST_LEASED_KEY = 1 << 20


def scope_alignments(series: Iterable[Series]) -> None:
    """Marks the series of one decoded frame whose alignments hold in that frame only,
    which are those on the own clock of a calculation in a contiguous read.
    """
    scope = uuid4()
    for s in series:
        if 0 < s.clock < _FIRST_LEASED_KEY:
            s._scope = scope


class ReadFrameAdapter:
    _aligned: bool
    _limited: bool
    _timestamps_included: bool
    _by_name: bool
    _names: dict[channel.Key, str]
    # _columns holds the frame column of each channel: the lookup that names a requested
    # channel, the last one when two name it, and the name or key of an added index.
    _columns: dict[channel.Key, channel.Lookup]
    # _paired holds the channels whose samples pair with the time of their clock.
    _paired: set[channel.Key]
    # _clocks holds the clock of each read channel: its index, or its own key for an
    # index.
    _clocks: set[channel.Key]
    # _calculated holds the read channels that calculations write.
    _calculated: set[channel.Key]
    _rank: dict[channel.Key | str, int]
    _read_clock: Callable[[channel.Key], None] | None
    _blocking: bool
    _clock_access: ClockAccess | None
    retriever: Retriever
    keys: list[channel.Key]
    codec: Codec

    def __init__(
        self,
        retriever: Retriever,
        *,
        reduction: Reduction | None = None,
        timestamps_included: bool = False,
        read_clock: Callable[[channel.Key], None] | None = None,
        blocking: bool = True,
    ):
        """
        :param timestamps_included: Also reads the index channel of each requested
            channel that the request leaves out. Frames hold the index series after
            the requested ones.
        :param read_clock: Asks the Core to read a clock, and raises AccessDenied when
            the caller may not. A frame calls it when the caller asks for a time that
            the frame lacks. Leave it out of a read that asks for no time.
        :param blocking: Whether a frame may wait for the answer of read_clock. Pass
            False when frames go to code on an event loop.
        """
        self.retriever = retriever
        # A min_max reduction picks the extremes of each channel on its own, so a data
        # sample does not keep the time of the index sample at its position.
        self._aligned = not (
            isinstance(reduction, LimitReduction) and reduction.aggregation == "min_max"
        )
        self._limited = isinstance(reduction, LimitReduction)
        self._timestamps_included = timestamps_included
        self._by_name = False
        self._names = {}
        self._columns = {}
        self._paired = set()
        self._clocks = set()
        self._calculated = set()
        self._rank = {}
        self._read_clock = read_clock
        self._blocking = blocking
        self._clock_access = None
        self.keys = []
        self.codec = Codec()

    def update(self, channels: channel.Params) -> None:
        self.apply(self.retrieve(channels))

    def retrieve(self, channels: channel.Params) -> ReadChannels:
        """Retrieves the channels for apply. Blocks on the Core and leaves the adapter
        as it is, so it can run in a thread while the adapter adapts frames.
        """
        lookups = channel.lookups(channels)
        found = self.retriever.look_up(lookups)
        fetched = list({ch.key: ch for ch in found}.values())
        if self._timestamps_included:
            fetched += self._retrieve_missing_indexes(fetched)
        return ReadChannels(lookups=lookups, found=found, fetched=fetched)

    def apply(self, channels: ReadChannels) -> None:
        """Replaces the channels of the adapter without blocking."""
        lookups, found, fetched = channels.lookups, channels.found, channels.fetched
        new_keys = [ch.key for ch in fetched]
        # The Core counts every update that carries keys, and both sides must agree on
        # the sequence number of each codec state.
        if len(new_keys) > 0:
            self.codec.update(
                keys=new_keys, data_types=[ch.data_type for ch in fetched]
            )
        self._names = {ch.key: ch.name for ch in fetched}
        self._columns = {ch.key: ref for ch, ref in zip(found, lookups, strict=True)}
        self._paired = {ch.key for ch in fetched if self._time_indexed(ch)}
        self._clocks = {ch.key if ch.is_index else ch.index for ch in fetched} - {0}
        self._calculated = {ch.key for ch in fetched if ch.calculated}
        self._by_name = any(isinstance(col, str) for col in self._columns.values())
        # An added index is keyed by key when its name is the text of another column.
        added = [ch for ch in fetched if ch.key not in self._columns]
        texts = Counter(
            [col for col in self._columns.values() if isinstance(col, str)]
            + [ch.name for ch in added]
        )
        self._columns.update(
            {ch.key: ch.name if texts[ch.name] == 1 else ch.key for ch in added}
        )
        self.keys = [ch.key for ch in fetched]
        if self._read_clock is not None:
            self._clock_access = ClockAccess(
                self._read_clock, readable=set(self.keys), blocking=self._blocking
            )
        self._rank = {}
        for i, key in enumerate(self.keys):
            self._rank.setdefault(key, i)
            self._rank.setdefault(self._column(key), i)

    def _column(self, key: channel.Key) -> channel.Key | str:
        return self._columns[key]

    def _time_indexed(self, ch: channel.Payload) -> bool:
        # A limit reduces the index but keeps every sample of a non-numeric channel.
        return self._aligned and not (self._limited and not ch.data_type.has_np)

    def _retrieve_missing_indexes(
        self, fetched: list[channel.Payload]
    ) -> list[channel.Payload]:
        present = {ch.key for ch in fetched}
        missing = {
            ch.index: None
            for ch in fetched
            if self._time_indexed(ch) and ch.index != 0 and ch.index not in present
        }
        if len(missing) == 0:
            return []
        return self.retriever.retrieve(list(missing))

    def adapt(self, fr: Frame, *, streamed: bool = False) -> Frame:
        """Sorts the frame's series into the order of the requested channels and
        records the channel names in the frame, the index of each channel (the clock of
        its last series), and the time series of each clock of a read channel, so a
        frame that holds only time still times the samples of an earlier frame.
        When any channel was requested by path, the frame is keyed by the lookup that
        names each requested channel, and by name for each index that the adapter adds,
        or by key when another column has that name.

        :param streamed: Whether a stream sent the frame. The time series beside the
            samples of calculations alone then repeats stamps that the index streams in
            a frame of its own, so it times the samples but is no column of the index.
        """
        # The Core can send channels the client has not adapted yet, so purge them.
        items = sorted(
            ((k, s) for k, s in fr.items() if k in self._rank),
            key=lambda item: self._rank[item[0]],
        )
        # A channel read across a change of its index holds series on its old clock too.
        named = self._clocks | {s.clock for _, s in items if s.clock != 0}
        times = [
            s
            for k, s in fr.items()
            if isinstance(k, channel.Key) and s.clock == k and k in named
        ]
        if streamed:
            repeated = {s.clock for k, s in items if k in self._calculated} - {
                s.clock for k, s in items if k not in self._calculated and k != s.clock
            }
            if len(repeated) > 0:
                items = [(k, s) for k, s in items if k not in repeated]
        fr.channels = [
            self._column(k) if self._by_name and isinstance(k, channel.Key) else k
            for k, _ in items
        ]
        fr.series = [s for _, s in items]
        fr.names.update(self._names)
        if self._by_name:
            fr._paths.update(
                {k: col for k, col in self._columns.items() if isinstance(col, str)}
            )
        fr.indexes.update(
            {
                k: s.clock
                for k, s in items
                if isinstance(k, channel.Key) and k in self._paired and s.clock != 0
            }
        )
        for time in times:
            fr._add_time(time)
        fr._clock_access = self._clock_access
        return fr

    async def ask_clocks(self, fr: Frame) -> None:
        """Asks the Core about each clock whose time the frame lacks, off the event
        loop, so that the frame can name a refused one.
        """
        if self._clock_access is None:
            return
        clocks = {s.clock for s in fr.series} - {0} - fr._times.keys()
        for clock in self._clock_access.unasked(clocks):
            await asyncio.to_thread(self._clock_access.ask, clock)


# The key that holds the time of the channels of a write. No write looks it up.
TIME = "time"


def _no_clock_error() -> ValidationError:
    return ValidationError(
        f'"{TIME}" sets the time of no channel in this write. To write to a channel '
        f'named "{TIME}", use its key.'
    )


def _is_record(data: object) -> bool:
    """Returns whether data labels its columns with record labels."""
    return isinstance(data, Mapping) or is_dataframe(data)


def _label_lookup(label: str) -> channel.Lookup:
    """Returns the lookup of a string label of a one-shot write. No channel has a key
    below MIN_KEY, so such digits are a path. 0 stays a key that finds no channel: it is
    the key of a channel that was never created.
    """
    lookup = channel.record_lookup(label)
    if isinstance(lookup, str) or lookup == 0 or lookup >= channel.MIN_KEY:
        return lookup
    return label


def channels_of_write(data: channel.Params | CrudeFrame[K]) -> channel.Params:
    """Returns the channels that a writer opens on for one write of data.

    :raises ValidationError: If data holds only "time".
    """
    columns = columns_of(data)
    if isinstance(columns, (str, channel.Key, channel.Payload)):
        columns = [columns]
    if _is_record(data):
        columns = [_label_lookup(c) if isinstance(c, str) else c for c in columns]
    channels = [c for c in columns if c != TIME]
    if len(channels) == 0 and len(columns) > 0:
        raise _no_clock_error()
    return channels


def check_labels_of_write(
    retriever: Retriever, data: channel.Params | CrudeFrame[K]
) -> None:
    """Checks the labels that a one-shot write of data can read as keys.

    :raises ValidationError: If a label is the name of a top-level channel with another
        key, since the data could go to the wrong channel.
    """
    columns = columns_of(data)
    if isinstance(columns, (str, channel.Key, channel.Payload)):
        return
    if not (_is_record(data) or isinstance(data, Frame)):
        return
    keys: dict[str, channel.Key] = {}
    for label in columns:
        if isinstance(label, str):
            key = _label_lookup(label)
            if isinstance(key, channel.Key) and key != 0:
                keys[label] = key
    if len(keys) == 0:
        return
    for ch in retriever.top_level(list(keys)):
        if ch.key != keys[ch.name]:
            raise ValidationError(
                f"{ch.name} is the name of channel {ch.key}, and also reads as the key "
                f"{keys[ch.name]}. Give the key as a number, or give the name in a "
                "list, with the data in series."
            )


def _is_frame(data: object) -> bool:
    """Returns whether a write of data can leave out a column that the writer does not
    hold.
    """
    return isinstance(data, (Frame, FramePayload)) or is_dataframe(data)


class WriteFrameAdapter:
    _adapter: dict[str, channel.Key]
    # _extra holds the frame columns that name no channel of the writer, until the next
    # update.
    _extra: set[channel.Lookup]
    _channels: dict[channel.Key, channel.Payload]
    # _named_as_key holds each name of a top-level channel of the writer that is also
    # the key of another one, with that key.
    _named_as_key: dict[str, channel.Key]
    _keys: list[channel.Key]
    # _clocks holds the clock of each stored channel: the key that its time is under.
    _clocks: dict[channel.Key, channel.Key]
    # _time_reserved is False when the open named a channel "time". Then "time" in a
    # write is that channel.
    _time_reserved: bool
    _err_on_extra_chans: bool
    _strict_data_types: bool
    _suppress_warnings: bool

    retriever: Retriever
    codec: Codec
    time_groups: list[list[channel.Key]] | None
    time_of: channel.Key | None
    arrival_timed: bool

    def __init__(
        self,
        *,
        retriever: Retriever,
        err_on_extra_chans: bool = True,
        strict_data_types: bool = False,
        suppress_warnings: bool = True,
    ):
        self.retriever = retriever
        self._adapter = {}
        self._extra = set()
        self._channels = {}
        self._named_as_key = {}
        self._keys = []
        self._clocks = {}
        self._time_reserved = True
        self._err_on_extra_chans = err_on_extra_chans
        self._strict_data_types = strict_data_types
        self._suppress_warnings = suppress_warnings
        self.codec = Codec()
        self.time_groups = None
        self.time_of = None
        self.arrival_timed = False

    def update(
        self,
        channels: channel.Params,
        *,
        time_groups: Sequence[channel.Params] | None = None,
        time_of: channel.Key | str | channel.Payload | None = None,
        arrival_timed: bool = False,
    ) -> None:
        lookups = channel.lookups(channels)
        groups = [channel.lookups(g) for g in time_groups or []]
        sources = [] if time_of is None else channel.lookups(time_of)
        refs = list(dict.fromkeys(chain(lookups, *groups, sources)))
        by_ref = dict(zip(refs, self.retriever.look_up(refs), strict=True))
        found = [by_ref[ref] for ref in lookups]
        self.time_groups = (
            None
            if time_groups is None
            else [[by_ref[r].key for r in g] for g in groups]
        )
        self.time_of = by_ref[sources[0]].key if len(sources) > 0 else None
        self.arrival_timed = arrival_timed
        results = list({ch.key: ch for ch in found}.values())
        self._adapter = {
            ref: ch.key
            for ch, ref in zip(found, lookups, strict=True)
            if isinstance(ref, str)
        }
        self._channels = {ch.key: ch for ch in results}
        self._named_as_key = {}
        # So a label of a record that names a top-level channel of the writer by digits
        # finds it, and not the channel with that key.
        for ch in results:
            key = channel.record_lookup(ch.name)
            if ch.group is None and isinstance(key, int):
                self._adapter[ch.name] = ch.key
                if key != ch.key and key in self._channels:
                    self._named_as_key[ch.name] = key
        self._clocks = {}
        self._time_reserved = TIME not in lookups
        self._extra = set()
        self._keys = [ch.key for ch in results]
        self.codec.update(
            keys=self._keys,
            data_types=[ch.data_type for ch in results],
        )

    def adapt_dict_keys(
        self, data: dict[channel.Payload | channel.Key | str, Any]
    ) -> dict[channel.Key, Any]:
        out = {}
        for k in data:
            out[self.adapt_to_key(self._record_label(k))] = data[k]
        return out

    @property
    def keys(self) -> list[channel.Key]:
        return self._keys

    def set_clocks(self, clocks: list[channel.Key]) -> None:
        """Sets the clock of each channel from the clocks that the Core returned for the
        open of the writer. The clock of a channel is its index channel. A channel with
        no index channel takes the clock that is the index of no channel. When the open
        declared groups, clocks holds the clock of each group, in their order. A channel
        in no group whose index channel also times a group takes the clock of that
        group.
        """
        indexes = {
            key: key if ch.is_index else ch.index
            for key, ch in self._channels.items()
            if not ch.virtual
        }
        if self.time_groups is not None:
            group_clocks = {
                key: clock
                for group, clock in zip(self.time_groups, clocks, strict=False)
                for key in group
                if key in indexes
            }
            # The Core copies the time of a group under each index channel of the group,
            # and refuses a write that holds one of them too.
            by_index = {indexes[key]: clock for key, clock in group_clocks.items()}
            by_channel = {
                key: key
                if self._channels[key].is_index
                else group_clocks.get(key, by_index.get(index, index))
                for key, index in indexes.items()
            }
            self._clocks = {k: clock for k, clock in by_channel.items() if clock != 0}
            return
        named = set(indexes.values())
        unnamed = next((c for c in clocks if c not in named), 0)
        by_channel = {key: index or unnamed for key, index in indexes.items()}
        self._clocks = {key: clock for key, clock in by_channel.items() if clock != 0}

    def is_cached(
        self,
        channels_or_data: channel.Params | CrudeFrame[K],
        *,
        is_write: bool = False,
    ) -> bool:
        """Returns False when an adapt of channels_or_data blocks on the Core to
        retrieve a channel. Set is_write when "time" is the time of a write, not a
        channel.
        """
        return len(self._uncached(channels_or_data, is_write=is_write)) == 0

    def resolve(
        self,
        channels_or_data: channel.Params | CrudeFrame[K],
        series: CrudeSeries | list[CrudeSeries] | None = None,
    ) -> None:
        """Retrieves the channels that an adapt of the same arguments needs, so that the
        adapt does not block. Can run in a thread.

        :raises: The error of the adapt, if a name is not a channel of the writer.
        """
        for name in self._uncached(channels_or_data, is_write=True):
            if _is_frame(channels_or_data):
                self._writer_key(name)
            else:
                self.adapt_to_key(name)
        # Only the channels of the writer are cached, so the adapt of another one fails.
        if not self.is_cached(channels_or_data, is_write=True):
            self.adapt(channels_or_data, series)

    def _uncached(
        self, channels_or_data: channel.Params | CrudeFrame[K], *, is_write: bool
    ) -> list[str]:
        columns = columns_of(channels_or_data)
        if isinstance(columns, (str, channel.Key, channel.Payload)):
            columns = [columns]
        if _is_record(channels_or_data):
            columns = [self._record_label(c) for c in columns]
        names = [
            c
            for c in columns
            if isinstance(c, str)
            and c not in self._adapter
            and not (is_write and self._is_time(c))
        ]
        if len(names) == 0 or not _is_frame(channels_or_data):
            return names
        return [n for n in names if n not in self._extra]

    def _is_time(self, column: channel.Payload | channel.Key | str) -> bool:
        return self._time_reserved and column == TIME

    def _column(self, ch: channel.Payload | channel.Key | str) -> channel.Key | str:
        """Returns the key of the channel that ch names, or TIME for the time of the
        write.
        """
        return TIME if self._is_time(ch) else self.adapt_to_key(ch)

    def _record_label[T](self, label: T) -> T | channel.Lookup:
        """Returns the lookup that a label of a record names. A string that holds only
        digits names a channel of the writer by its name first, and is a key otherwise.

        :raises ValidationError: if label is the name of one channel of the writer and
            the key of another.
        """
        if not isinstance(label, str):
            return label
        lookup = channel.record_lookup(label)
        if isinstance(lookup, str):
            return lookup
        named = self._adapter.get(label)
        if named is None:
            return lookup
        self._check_label(label)
        return label

    def _check_label(self, label: str) -> None:
        """Checks a string label of a record, or of a frame, which can come from one.

        :raises ValidationError: if label is the name of one channel of the writer and
            the key of another.
        """
        key = self._named_as_key.get(label)
        if key is None:
            return
        raise ValidationError(
            f"{label} is the name of channel {self._adapter[label]} and the key of "
            f"channel {self._channels[key].name}, and the writer holds both. Give the "
            "key as a number."
        )

    def adapt_to_key(self, ch: channel.Payload | channel.Key | str) -> channel.Key:
        """Returns the key of the channel that ch names. A string is always a path."""
        if isinstance(ch, channel.Key):
            return ch
        if isinstance(ch, channel.Payload):
            return ch.key
        key = self._adapter.get(ch)
        if key is None:
            key = self.retriever.look_up(ch)[0].key
            # The writer holds its channels until the next update, so a path that the
            # Core found keeps its key.
            if key in self._channels:
                self._adapter[ch] = key
        return key

    def _writer_key(self, col: channel.Lookup) -> channel.Key | None:
        """Returns the key of the channel of the writer that col names, or None when col
        names no channel of the writer.
        """
        if col in self._extra:
            return None
        try:
            key = self.adapt_to_key(col)
        except NotFoundError:
            key = None
        if key not in self._channels:
            self._extra.add(col)
            return None
        return key

    def adapt(
        self,
        channels_or_data: (
            channel.Payload | list[channel.Payload] | channel.Params | CrudeFrame[K]
        ),
        series: CrudeSeries | list[CrudeSeries] | None = None,
    ) -> Frame:
        frame = self._adapt(channels_or_data, series)
        extra = {
            c
            for c in frame.channels
            if c != TIME and not (isinstance(c, channel.Key) and c in self._channels)
        }
        if extra:
            raise PathError("keys", ValidationError(f"frame has extra keys {extra}"))
        if TIME in frame.channels:
            frame = self._expand_time(frame)
        elif (
            self.time_of is None
            and not self.arrival_timed
            and (stamps := datetime_index_of(channels_or_data)) is not None
            and len(self._open_clocks(frame.channels)) > 0
        ):
            check_no_missing(stamps)
            frame.append(TIME, Series(stamps))
            frame = self._expand_time(frame)

        for i, (col, series) in enumerate(
            zip(frame.channels, frame.series, strict=True)
        ):
            ch = self._channels.get(col) if isinstance(col, channel.Key) else None
            # A clock that is no channel of the writer holds converted time.
            if ch is None:
                continue
            if series.data_type != ch.data_type:
                if self._strict_data_types:
                    raise PathError(
                        str(ch.key),
                        ValidationError(
                            f"Data type {ch.data_type} for channel {ch} does "
                            + f"not match series data type {series.data_type}.",
                        ),
                    )
                if not self._suppress_warnings and not (
                    ch.data_type == DataType.TIMESTAMP
                    and series.data_type == DataType.INT64
                ):
                    warnings.warn(
                        f"""Series for channel {ch.name} has type {series.data_type} but
                        channel expects type {ch.data_type}. We can safely convert
                        between the two, but this can cause performance degradations
                        and is not recommended. To suppress this warning,
                        set suppress_warnings=True when constructing the writer. To
                        raise an error instead, set strict=True when constructing
                        the writer.""",
                        stacklevel=3,
                    )
                frame.series[i] = series.astype(ch.data_type)
        return frame

    def _open_clocks(self, channels: Sequence[channel.Key | str]) -> list[channel.Key]:
        """Returns each clock of channels that is not one of channels."""
        held = set(channels)
        clocks = (self._clocks.get(c) for c in channels if isinstance(c, channel.Key))
        return list(dict.fromkeys(c for c in clocks if c is not None and c not in held))

    def _expand_time(self, frame: Frame) -> Frame:
        """Puts the time of frame under each clock of its channels, and returns frame. A
        channel whose index channel is in the frame has its time already.

        :raises ValidationError: If the time is the time of no channel, or holds
            samples that are no numbers.
        """
        channels: list[channel.Key] = []
        series: list[Series] = []
        times: list[Series] = []
        for col, data in zip(frame.channels, frame.series, strict=True):
            if isinstance(col, channel.Key):
                channels.append(col)
                series.append(data)
            else:
                if data.data_type.is_variable or data.data_type == DataType.UUID:
                    raise PathError(
                        TIME,
                        ValidationError(
                            f"the time of a write cannot hold {data.data_type} samples"
                        ),
                    )
                times.append(data)
        clocks = self._open_clocks(channels)
        if len(clocks) == 0:
            raise _no_clock_error()
        for clock in clocks:
            for time in times:
                channels.append(clock)
                # A time from a read names the clock that it was read on.
                series.append(
                    Series(time, clock=0)
                    if clock in self._channels
                    else self._clock_time(clock, time)
                )
        # A new Frame would build each series again.
        frame.channels = [*channels]
        frame.series = series
        return frame

    def _clock_time(self, clock: channel.Key, time: Series) -> Series:
        """Returns time as the time of a clock that is no channel of the writer. The
        codec takes such a key only from a series that names it as its clock.
        """
        if time.data_type != DataType.TIMESTAMP:
            if self._strict_data_types:
                raise PathError(
                    TIME,
                    ValidationError(
                        f"Data type {DataType.TIMESTAMP} for the time of a write does "
                        f"not match series data type {time.data_type}."
                    ),
                )
            time = time.astype(DataType.TIMESTAMP)
        return Series(time, clock=clock)

    def _adapt(
        self,
        channels_or_data: (
            channel.Payload | list[channel.Payload] | channel.Params | CrudeFrame[K]
        ),
        series: CrudeSeries | list[CrudeSeries] | None = None,
    ) -> Frame:
        if isinstance(channels_or_data, (str, channel.Key, channel.Payload)):
            kind = "name" if isinstance(channels_or_data, str) else "key"
            if series is None:
                raise ValidationError(
                    f"""
                Received a single channel {kind}
                but no data.
                """
                )
            key = self._column(channels_or_data)
            if is_crude_series(series):
                return Frame([key], [self._series(key, series)])
            # For a JSON channel, a list of lists is one series of array samples.
            if self._is_json(key) and all(
                issubclass(t, JSON_SAMPLE_TYPES) for t in set(map(type, series))
            ):
                samples = np.empty(len(series), dtype=object)
                for i, s in enumerate(series):
                    samples[i] = s
                return Frame([key], [Series(samples, data_type=DataType.JSON)])
            raise ValidationError(
                f"""
                Received a single channel {kind}
                but multiple series.
                """
            )

        if isinstance(channels_or_data, (list, tuple)):
            if series is None:
                raise ValidationError(
                    f"""
                Received {len(channels_or_data)} channels but no series.
                """
                )
            series_list: list[CrudeSeries] = (
                list(series) if isinstance(series, list) else [series]
            )
            n_channels, n_series = len(channels_or_data), len(series_list)
            if n_series != n_channels:
                raise ValidationError(
                    f"Received {n_channels} channels but {n_series} series."
                )
            channels: list[channel.Key | str] = []
            o_series: list[Series] = []
            for i, ch in enumerate(channels_or_data):
                key = self._column(ch)
                channels.append(key)
                o_series.append(self._series(key, series_list[i]))

            return Frame(channels, o_series)

        if isinstance(channels_or_data, FramePayload):
            channels_or_data = Frame(channels_or_data)

        if isinstance(channels_or_data, Frame) or is_dataframe(channels_or_data):
            columns: list[CrudeSeries]
            labels: list[channel.Key | str]
            if isinstance(channels_or_data, Frame):
                labels = cols = channels_or_data.channels
                columns = list(channels_or_data.series)
                if len(self._named_as_key) > 0:
                    for label in labels:
                        if isinstance(label, str):
                            self._check_label(label)
            else:
                labels = list(channels_or_data.columns)
                cols = [self._record_label(label) for label in labels]
                columns = [channels_or_data[label] for label in labels]
            adapted_channels: list[channel.Key | str] = []
            adapted_series: list[Series] = []
            for label, col, column in zip(labels, cols, columns, strict=True):
                col_key: channel.Key | str | None = col
                if isinstance(label, str) and not self._is_time(label):
                    col_key = self._writer_key(col)
                if col_key is None:
                    if self._err_on_extra_chans:
                        raise ValidationError(
                            f"Channel '{label}' was not provided in the list of "
                            f"channels when the writer was opened."
                        )
                    continue
                # Series checks a JSON column, where None is a value.
                if not self._is_json(col_key):
                    check_no_missing(column)
                adapted_channels.append(col_key)
                adapted_series.append(self._series(col_key, column))
            return Frame(channels=adapted_channels, series=adapted_series)

        if isinstance(channels_or_data, Mapping):
            dict_channels: list[channel.Key | str] = []
            dict_series: list[Series] = []
            for k, v in channels_or_data.items():
                key = self._column(self._record_label(k))
                dict_channels.append(key)
                dict_series.append(self._series(key, v))

            return Frame(dict_channels, dict_series)

        raise TypeError(
            f"""Cannot construct frame from {channels_or_data} and {series}"""
        )

    def _series(self, key: channel.Key | str, data: CrudeSeries) -> Series:
        data_type = self._data_type(key)
        # One bytes value is one sample of these types. Elsewhere it is a buffer.
        if isinstance(data, bytes) and data_type in (DataType.BYTES, DataType.VIDEO):
            data = [data]
        # Any value is a JSON sample, and a video sample is bytes, so the samples alone
        # cannot tell that they belong to a JSON or a video channel.
        if data_type not in (DataType.JSON, DataType.VIDEO) or isinstance(
            data, (Series, MultiSeries, bytes)
        ):
            return Series(data)
        return Series(data, data_type=data_type)

    def _is_json(self, key: channel.Key | str) -> bool:
        return self._data_type(key) == DataType.JSON

    def _data_type(self, key: channel.Key | str) -> DataType | None:
        ch = self._channels.get(key) if isinstance(key, channel.Key) else None
        return None if ch is None else ch.data_type
