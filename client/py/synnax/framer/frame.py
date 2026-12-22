#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

# On Python 3.15 and later, pandas loads on first use. Older versions ignore this.
__lazy_modules__ = ["pandas", "pandas.api.extensions"]

import sys
from bisect import bisect_left, bisect_right
from collections import Counter
from collections.abc import Iterator, Mapping, Sequence
from functools import cache
from itertools import chain
from typing import TypeIs, TypeVar, overload, override
from uuid import UUID

import numpy as np
import numpy.typing as npt
import pandas as pd
from pandas import DataFrame
from pandas.api.extensions import ExtensionDtype
from pydantic import BaseModel, Field

import synnax.channel.payload as channel
from synnax.exceptions import (
    AccessDenied,
    MultipleFoundError,
    NotFoundError,
    ValidationError,
)
from synnax.framer.clock_access import ClockAccess
from synnax.telem import (
    CrudeSeries,
    DataType,
    MultiSeries,
    Series,
    TypedCrudeSeries,
)


class FramePayload(BaseModel):
    keys: list[channel.Key]
    series: list[Series]

    def __init__(
        self,
        keys: list[channel.Key] | None = None,
        series: list[Series] | None = None,
    ):
        if series is None:
            series = []
        if keys is None:
            keys = []
        super().__init__(series=series, keys=keys)


class Frame:
    """
    A frame is a collection of telemetry series mapped to particular channels. Frames
    can be keyed by channel name, channel key, or both. Frames read from the Core
    carry the time of the channels they read. Use time() to get it.

    :ivar names: The names of channels in the frame, by channel key. Frames read from
        the Core carry the names of the channels they read.
    :ivar indexes: The key of the index channel of each channel, by channel key. An
        index channel is its own index. Frames read from the Core carry the indexes of
        the channels they read: for a channel read across a change of index, the index
        of its last series.
    """

    channels: list[channel.Key | str]
    series: list[Series] = Field(default_factory=list)
    names: dict[channel.Key, str]
    indexes: dict[channel.Key, channel.Key]
    # _times holds the time series of each clock, by clock key.
    _times: dict[int, list[Series]]
    # _paths holds the text that keys each channel of a read by name or path, by channel
    # key.
    _paths: dict[channel.Key, str]
    # _clock_access tells whether the caller may read a clock whose time the frame
    # lacks. None for a frame that no timed read made.
    _clock_access: ClockAccess | None

    @overload
    def __init__(
        self,
        channels: list[channel.Key | str],
        series: Sequence[TypedCrudeSeries] | None = None,
    ) -> None:
        """Builds a frame from a list that mixes channel keys and names."""

    @overload
    def __init__(
        self,
        channels: (
            list[channel.Key]
            | tuple[channel.Key, ...]
            | list[str]
            | tuple[str, ...]
            | DataFrame
            | Frame
            | FramePayload
            | Mapping[channel.Key, TypedCrudeSeries]
            | Mapping[str, TypedCrudeSeries]
            | None
        ) = None,
        series: Sequence[TypedCrudeSeries] | None = None,
    ) -> None: ...

    def __init__(
        self,
        channels: (
            list[channel.Key | str]
            | list[channel.Key]
            | tuple[channel.Key, ...]
            | list[str]
            | tuple[str, ...]
            | DataFrame
            | Frame
            | FramePayload
            | Mapping[channel.Key, TypedCrudeSeries]
            | Mapping[str, TypedCrudeSeries]
            | None
        ) = None,
        series: Sequence[TypedCrudeSeries] | None = None,
    ) -> None:
        self.names = {}
        self.indexes = {}
        self._times = {}
        self._paths = {}
        self._clock_access = None
        if isinstance(channels, Frame):
            self.channels = channels.channels
            self.series = channels.series
            self.names = channels.names
            self.indexes = channels.indexes
            self._times = channels._times
            self._paths = channels._paths
            self._clock_access = channels._clock_access
        elif isinstance(channels, FramePayload):
            self.channels = list(channels.keys)
            self.series = channels.series
        elif is_dataframe(channels):
            self.channels = list(channels.columns)
            for i in range(len(self.channels)):
                column = channels.iloc[:, i]
                # Series checks an object column, where None can be a JSON value.
                if column.dtype != object:
                    check_no_missing(column)
            self.series = [Series(data=channels[k]) for k in self.channels]
        elif isinstance(channels, Mapping):
            self.channels = list(channels.keys())
            self.series = [Series(d) for d in channels.values()]
        elif channels is None or isinstance(channels, (list, tuple)):
            self.series = [] if series is None else [Series(d) for d in series]
            self.channels = list(channels) if channels else []
        else:
            raise ValueError(f"""
                [Frame] - invalid construction arguments. Received {channels}
                and {series}.
            """)

    @override
    def __str__(self) -> str:
        # A print asks the Core for nothing.
        return self._tabulate(check_access=False).__str__()

    @overload
    def append(self, col_or_frame: channel.Key | str, series: Series) -> None:
        """Adds a new series to the frame for the given channel.
        :param col_or_frame: The channel key or name to append the series to.
        :param series: The series to append to the frame
        """

    @overload
    def append(self, col_or_frame: Frame) -> None:
        """Appends the given frame to the current frame, modifying the current frame in
        place.
        :param col_or_frame: The frame to append to the current frame.
        """

    def append(
        self,
        col_or_frame: channel.Key | str | Frame,
        series: Series | None = None,
    ) -> None:
        """Appends a frame or series to the current frame. If a frame is provided, the
        series and channels from the frame are appended to the current frame. If a
        series is provided, the series is appended to the frame for the given channel.
        :param col_or_frame: The channel key or name to append the series to, or the
            frame to append to the current frame.
        :param series: The series to append to the frame, if col_or_frame is a channel
            key or name.
        """
        if isinstance(col_or_frame, Frame):
            self.series.extend(col_or_frame.series)
            self.channels.extend(col_or_frame.channels)
            self.names.update(col_or_frame.names)
            self.indexes.update(col_or_frame.indexes)
            self._paths.update(col_or_frame._paths)
            for clock, times in col_or_frame._times.items():
                self._times.setdefault(clock, []).extend(times)
            self._clock_access = self._clock_access or col_or_frame._clock_access
        else:
            if series is None:
                raise ValueError("series must be provided when appending a channel")
            self.series.append(series)
            self.channels.append(col_or_frame)

    def items(
        self,
    ) -> Iterator[tuple[channel.Key | str, Series]]:
        """
        Returns a generator of tuples containing the channel and series for each channel
        in the frame.
        """
        return zip(self.channels, self.series, strict=True)

    @overload
    def __getitem__(self, key: channel.Key | str) -> MultiSeries:
        """Gets the series of a channel by its key or name. A name also finds a
        channel keyed by key when the frame knows its name.

        :raises MultipleFoundError: If two channels in the frame share the name.
        """

    @overload
    def __getitem__(self, key: npt.NDArray[np.bool_]) -> DataFrame:
        """Selects the rows of to_df() where the boolean mask is true. The mask has one
        value for each row of to_df(). When the caller may not read the time of a
        channel, the result has a RangeIndex.
        """

    def __getitem__(
        self, key: channel.Key | str | npt.NDArray[np.bool_]
    ) -> MultiSeries | DataFrame:
        if not isinstance(key, (channel.Key, str)):
            return self._tabulate(check_access=False)[key]
        cols = self._columns(key)
        return MultiSeries(
            [self.series[i] for i, k in enumerate(self.channels) if k in cols]
        )

    def _columns(self, key: channel.Key | str) -> set[channel.Key | str]:
        if isinstance(key, channel.Key):
            cols: set[channel.Key | str] = {key}
            if key in self._paths:
                cols.add(self._paths[key])
            name = self.names.get(key)
            if name is not None and list(self.names.values()).count(name) == 1:
                cols.add(name)
            return cols
        keys = self._keys(key)
        if len(keys) > 1:
            raise MultipleFoundError(
                f"Channels {keys} in the frame share the name {key}. Use a key."
            )
        return {key, *keys, *(self._paths[k] for k in keys if k in self._paths)}

    @overload
    def get(
        self, key: channel.Key | str, default: None = None
    ) -> MultiSeries | None: ...

    @overload
    def get(self, key: channel.Key | str, default: MultiSeries) -> MultiSeries: ...

    def get(
        self, key: channel.Key | str, default: MultiSeries | None = None
    ) -> MultiSeries | None:
        """Gets the series of a channel by its key or name.

        :param key: The channel key or name to get the series for.
        :param default: The value to return when the frame has no series for the
            channel.
        :returns: The series of the channel, or default when the frame has no series
            for the channel.
        """
        if key not in self:
            return default
        return self[key]

    def _add_time(self, series: Series) -> None:
        """Adds series to the time of its clock. A read adds the time of the channels it
        reads; a time series is never a channel of the frame.
        """
        self._times.setdefault(series.clock, []).append(series)

    @overload
    def time(self, target: channel.Key | str) -> MultiSeries:
        """Gets the time of a channel: one time series for each series of the channel,
        with the same length.
        """

    @overload
    def time(self, target: Series) -> Series:
        """Gets the time series of one series of the frame, with the same length."""

    def time(self, target: channel.Key | str | Series) -> MultiSeries | Series:
        """Gets the time of a channel by its key or name, or of one series. When the
        frame lacks the time, the first call asks the Core why, and blocks on it.

        :raises AccessDenied: If the caller may read the channel but not its time.
        :raises NotFoundError: If the frame holds no time for the channel or series:
            the read marked the channel untimed, its stamps are in another frame of the
            read, or it has no index.
        """
        if isinstance(target, Series):
            return self._time_of(target, "the series", {})
        name = (
            self.names.get(target, str(target)) if isinstance(target, int) else target
        )
        lookups: dict[int, _ClockTimes] = {}
        return MultiSeries(
            [self._time_of(s, name, lookups) for s in self[target].series]
        )

    def _time_of(
        self, series: Series, name: str, lookups: dict[int, _ClockTimes]
    ) -> Series:
        if series.clock not in lookups:
            lookups[series.clock] = _ClockTimes(self._times.get(series.clock, []))
        time = lookups[series.clock].slice(series)
        if time is not None:
            return time
        if series.clock == 0:
            raise NotFoundError(
                f"The frame holds no time for {name}, which has no index"
            )
        col = next((k for k, s in self.items() if s is series), name)
        self._check_clock_access(
            series.clock,
            self.names.get(col, col) if isinstance(col, channel.Key) else col,
        )
        raise NotFoundError(
            f"The frame holds no time for {name}. The read marked it untimed, or its "
            "stamps are in another frame of the read. To get them in this frame, leave "
            "its index out of the read"
        )

    def _check_clock_access(self, clock: int, name: object) -> None:
        """Raises AccessDenied if the caller may not read the clock, which holds the
        time of the channel with the name.
        """
        if self._clock_access is not None and self._clock_access.denied(clock):
            raise AccessDenied(
                f"No access to the time of {name}. Its times are on channel {clock}. "
                "Ask an administrator for access to that channel. You can still read "
                f"the values of {name}"
            )

    def to_payload(self) -> FramePayload:
        """Converts the frame to its payload for transport over the network, for
        internal use.
        :raises: ValidationError if the frame is keyed by channel name instead of key.
        """
        if not all(isinstance(k, channel.Key) for k in self.channels):
            diff = [k for k in self.channels if not isinstance(k, channel.Key)]
            raise ValidationError(f"""
            Cannot convert a frame that contains channel names to a payload.
            The following channels are invalid: {diff}
            """)
        keys: list[channel.Key] = [k for k in self.channels if isinstance(k, int)]
        return FramePayload(keys=keys, series=self.series)

    def to_df(self) -> DataFrame:
        """Converts the frame to a pandas DataFrame with one column per channel. The
        columns are in the order the channels first appear in the frame. Each column
        is the channel name, or the channel key when the frame does not know the name
        or when two channels in the frame share the name.

        When the frame holds the time of every channel, the DataFrame index is a UTC
        DatetimeIndex and the index channels are not columns. The DatetimeIndex has the
        name of the index channel when the frame holds one as a channel, or else "time".
        Each sample takes the time of its own series' index, in the order of the data.
        Channels on different index channels are joined on time, and a cell is blank
        when its channel has no sample at that time. Integer columns with blanks use
        pandas nullable dtypes, such as Int64. When the frame does not hold the time of
        a channel, the DataFrame index is a RangeIndex, and the first call asks the Core
        why, and blocks on it.

        :raises AccessDenied: If the caller may read a channel but not its time. The
            frame still gives the values of the channel by its key or name.
        """
        return self._tabulate(check_access=True)

    def _tabulate(self, *, check_access: bool) -> DataFrame:
        """Returns the DataFrame of the frame, by position when a channel has no time.
        With check_access, it raises AccessDenied when the caller may not read one.
        """
        names = self._column_names()
        if len(names) == 0:
            return DataFrame()
        # A series read from the Core names its clock; one built by hand takes the index
        # of its channel.
        indexes: dict[channel.Key | str, channel.Key] = {}
        clocks: dict[channel.Key | str, list[int]] = {}
        times: dict[int, Sequence[Series]] = {}
        timed = True
        for k in names:
            idx = self._index(k)
            if idx is None:
                timed = False
                continue
            clocks[k] = [s.clock or idx for s in self[k].series]
            for c in set(clocks[k]):
                clock_times = self._clock_times(c)
                if clock_times is None:
                    timed = False
                    if check_access:
                        self._check_clock_access(c, names[k])
                    continue
                times[c] = clock_times
            indexes[k] = idx
        if not timed:
            return self._by_position()
        index_cols = {idx: k for k, idx in indexes.items() if self._key(k) == idx}
        held = {c for cs in clocks.values() for c in cs}
        lookups = {c: _ClockTimes(times[c]) for c in held}
        merged = _time_index(
            np.unique(np.concatenate([t.to_numpy() for c in held for t in times[c]]))
        )
        only = next(iter(held))
        merged.name = (
            names[index_cols[only]] if len(held) == 1 and only in index_cols else "time"
        )
        data: dict[channel.Key | str, pd.Series] = {}
        for k in names:
            if k in index_cols.values():
                continue
            t = _time_index(_sample_times(self[k].series, clocks[k], lookups))
            if len(t) == len(merged):
                data[names[k]] = _column(self[k], t)
            else:
                data[names[k]] = _column(self[k], t, blanks=True).reindex(merged)
        return DataFrame(data, index=merged)

    def _column_names(self) -> dict[channel.Key | str, channel.Key | str]:
        """Returns the DataFrame column of each channel, in order of appearance."""
        cols = {
            k: self.names.get(k, k) if isinstance(k, channel.Key) else k
            for k in self.channels
        }
        counts = Counter(cols.values())
        return {k: name if counts[name] == 1 else k for k, name in cols.items()}

    def _by_position(self) -> DataFrame:
        """Returns the DataFrame of the values with no time."""
        names = self._column_names()
        return DataFrame({name: _column(self[k]) for k, name in names.items()})

    def _clock_times(self, clock: int) -> Sequence[Series] | None:
        if clock in self._times:
            return self._times[clock]
        if clock in self:
            return self[clock].series
        return None

    def _key(self, key: channel.Key | str) -> channel.Key | None:
        if isinstance(key, channel.Key):
            return key
        keys = self._keys(key)
        return keys[0] if len(keys) == 1 else None

    def _keys(self, text: str) -> list[channel.Key]:
        """Returns the keys of the channels that text names, by path or by name."""
        if text in self._paths.values():
            return [k for k, path in self._paths.items() if path == text]
        return [k for k, name in self.names.items() if name == text]

    def _index(self, key: channel.Key | str) -> channel.Key | None:
        k = self._key(key)
        return None if k is None else self.indexes.get(k)

    def __contains__(self, key: channel.Key | str) -> bool:
        return not self._columns(key).isdisjoint(self.channels)


def _column(
    series: MultiSeries, index: pd.DatetimeIndex | None = None, *, blanks: bool = False
) -> pd.Series:
    dtype: ExtensionDtype | np.dtype | None
    if series.data_type is not None and series.data_type.has_np:
        values = series.to_numpy()
        # An integer column that will hold blanks needs a nullable dtype.
        dtype = _nullable_ints().get(values.dtype) if blanks else None
        return pd.Series(values, index=index, dtype=dtype)
    # pandas would turn the nulls of a JSON column into NaN and its integers into
    # floats, so the column keeps each sample as is.
    dtype = np.dtype(object) if series.data_type == DataType.JSON else None
    return pd.Series(list(series), index=index, dtype=dtype)


class _ClockTimes:
    """The time series of one clock, sorted by alignment for each scope and alignment
    multiple, so that finding the time of a data series takes a binary search.
    """

    def __init__(self, times: Sequence[Series]) -> None:
        self.times = times
        self._sorted: dict[tuple[UUID | None, int], _SortedTimes] = {}
        for t in sorted(times, key=lambda t: int(t.alignment)):
            if len(t) > 0:
                key = (t._scope, t.alignment_multiple)
                self._sorted.setdefault(key, _SortedTimes()).append(t)

    def slice(self, series: Series) -> Series | None:
        """Returns the stamps at the alignments of series, in its order, or None if the
        time series in its scope do not hold every one. The stamps can come from
        several time series.

        :raises ValueError: If two time series hold different stamps for a sample.
        """
        step = series.alignment_multiple
        times = self._sorted.get((series._scope, step))
        if times is None:
            return None
        at, count = int(series.alignment), len(series)
        same = times.starting_at(at, count)
        if same is not None:
            return same
        pieces = times.overlapping(at, count, step)
        whole = next((t for _, t in pieces if len(t) == count), None)
        if len(pieces) < 2:
            return whole
        stamps = np.empty(count, dtype=np.int64)
        held = np.zeros(count, dtype=np.bool_)
        for start, t in pieces:
            piece = np.asarray(t.to_numpy(), np.int64)
            end = start + len(piece)
            if np.any(held[start:end] & (stamps[start:end] != piece)):
                raise ValueError(
                    "The frame holds two times for one sample, because it joins reads "
                    "that overlap. Take the time of each read from its own frame."
                )
            stamps[start:end] = piece
            held[start:end] = True
        if whole is not None:
            return whole
        if not held.all():
            return None
        return Series(
            stamps,
            data_type=pieces[0][1].data_type,
            alignment=series.alignment,
            alignment_multiple=step,
            clock=series.clock,
        )


class _SortedTimes:
    """Time series that share an alignment multiple, in ascending order of alignment."""

    def __init__(self) -> None:
        self._times: list[Series] = []
        self._starts: list[int] = []
        # _ends holds, for each time series, the highest end of it and the ones before
        # it, where a search back can stop.
        self._ends: list[int] = []

    def append(self, t: Series) -> None:
        start = int(t.alignment)
        end = start + len(t) * t.alignment_multiple
        self._times.append(t)
        self._starts.append(start)
        self._ends.append(max(end, self._ends[-1]) if len(self._ends) > 0 else end)

    def starting_at(self, at: int, count: int) -> Series | None:
        """Returns the first time series that starts at an alignment and holds count
        stamps.
        """
        i = bisect_left(self._starts, at)
        while i < len(self._starts) and self._starts[i] == at:
            if len(self._times[i]) == count:
                return self._times[i][:]
            i += 1
        return None

    def overlapping(self, at: int, count: int, step: int) -> list[tuple[int, Series]]:
        """Returns the stamps that each time series holds of the count samples from an
        alignment on, with the position of the first one.
        """
        pieces: list[tuple[int, Series]] = []
        i = bisect_right(self._starts, at + max(count - 1, 0) * step)
        while i > 0 and self._ends[i - 1] >= at:
            i -= 1
            offset, rest = divmod(at - self._starts[i], step)
            if rest != 0:
                continue
            piece = self._times[i][max(offset, 0) : max(offset + count, 0)]
            if len(piece) > 0 or (count == 0 and offset <= len(self._times[i])):
                pieces.append((max(-offset, 0), piece))
        return pieces


def _sample_times(
    series: Sequence[Series], clocks: Sequence[int], lookups: Mapping[int, _ClockTimes]
) -> npt.NDArray[np.int64]:
    """Returns the stamp of each sample of a channel, where clocks holds the clock of
    each of its series.
    """
    # Series built by hand default to alignment 0, so their position names a sample.
    if len(set(clocks)) == 1:
        times = lookups[clocks[0]].times
        scoped = any(s._scope is not None for s in chain(series, times))
        if not scoped and np.array_equal(_alignments(series), _alignments(times)):
            return _stamps(times)
    stamps: list[Series] = []
    for s, c in zip(series, clocks, strict=True):
        time = lookups[c].slice(s)
        if time is None:
            raise ValueError(
                "A channel has samples at alignments its index does not hold."
            )
        stamps.append(time)
    return _stamps(stamps)


def _stamps(times: Sequence[Series]) -> npt.NDArray[np.int64]:
    return np.concatenate(
        [
            np.empty(0, dtype=np.int64),
            *(np.asarray(t.to_numpy(), np.int64) for t in times),
        ]
    )


def _alignments(series: Sequence[Series]) -> npt.NDArray[np.uint64]:
    return np.concatenate(
        [
            np.empty(0, dtype=np.uint64),
            *(
                np.uint64(int(s.alignment))
                + np.arange(len(s), dtype=np.uint64) * np.uint64(s.alignment_multiple)
                for s in series
            ),
        ]
    )


def _time_index(stamps: npt.NDArray[np.int64]) -> pd.DatetimeIndex:
    return pd.to_datetime(stamps, unit="ns", utc=True)


# A blank in a NumPy integer column makes it float64, which corrupts values above 2^53.
@cache
def _nullable_ints() -> Mapping[np.dtype, ExtensionDtype]:
    return {
        np.dtype(np.int8): pd.Int8Dtype(),
        np.dtype(np.int16): pd.Int16Dtype(),
        np.dtype(np.int32): pd.Int32Dtype(),
        np.dtype(np.int64): pd.Int64Dtype(),
        np.dtype(np.uint8): pd.UInt8Dtype(),
        np.dtype(np.uint16): pd.UInt16Dtype(),
        np.dtype(np.uint32): pd.UInt32Dtype(),
        np.dtype(np.uint64): pd.UInt64Dtype(),
    }


# Bound per call, so a typed mapping of keys, names, payloads, or a mix matches.
K = TypeVar(
    "K",
    bound=channel.Key | str | channel.Payload,
    default=channel.Key | str | channel.Payload,
)
type CrudeFrame[
    K: channel.Key | str | channel.Payload = channel.Key | str | channel.Payload
] = Frame | FramePayload | Mapping[K, CrudeSeries] | DataFrame


def is_dataframe(value: object) -> TypeIs[DataFrame]:
    """Returns whether value is a pandas DataFrame, without loading pandas."""
    # A value cannot be a DataFrame while pandas is not loaded.
    return "pandas" in sys.modules and isinstance(value, DataFrame)


def check_no_missing(column: object) -> None:
    """Checks that a column of a DataFrame has no missing cell. Any other column passes.

    :raises ValueError: If a cell is missing, with the name of the column.
    """
    if "pandas" not in sys.modules or not isinstance(column, pd.Series):
        return
    if not column.isna().any():
        return
    raise ValueError(
        f"pandas column {column.name!r} has missing values. A blank cell and a NaN "
        "sample look the same in pandas, so write a mapping of channels to data to "
        "store NaN."
    )


def datetime_index_of(data: object) -> pd.Series | None:
    """Returns the DatetimeIndex of a DataFrame as a column, or None for other data."""
    if not is_dataframe(data) or not isinstance(data.index, pd.DatetimeIndex):
        return None
    return data.index.to_series(name="index")


def columns_of[C: channel.Key | str | channel.Payload](
    data: channel.Params | CrudeFrame[C],
) -> channel.Params:
    """Returns the channels that a write of data names."""
    if isinstance(data, Mapping):
        return list(data.keys())
    if isinstance(data, Frame):
        return data.channels
    if isinstance(data, FramePayload):
        return data.keys
    if is_dataframe(data):
        return list(data.columns)
    return data
