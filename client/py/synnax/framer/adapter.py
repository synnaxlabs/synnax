#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import warnings
from collections import Counter
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from itertools import chain
from typing import Any

import numpy as np

import synnax.channel.payload as channel
from synnax.channel.retrieve import Retriever
from synnax.exceptions import NotFoundError, PathError, ValidationError
from synnax.framer.codec import Codec
from synnax.framer.frame import (
    CrudeFrame,
    Frame,
    FramePayload,
    K,
    check_no_missing,
    columns_of,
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
    _rank: dict[channel.Key | str, int]
    retriever: Retriever
    keys: list[channel.Key]
    codec: Codec

    def __init__(
        self,
        retriever: Retriever,
        *,
        reduction: Reduction | None = None,
        timestamps_included: bool = False,
    ):
        """
        :param timestamps_included: Also reads the index channel of each requested
            channel that the request leaves out. Frames hold the index series after
            the requested ones.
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
        self._rank = {}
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
        # The text of a channel's key names the channel as its key does.
        self._columns = {
            ch.key: ch.key if ref == str(ch.key) else ref
            for ch, ref in zip(found, lookups, strict=True)
        }
        self._paired = {ch.key for ch in fetched if self._time_indexed(ch)}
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

    def adapt(self, fr: Frame) -> Frame:
        """Sorts the frame's series into the order of the requested channels and
        records the channel names in the frame, the index of each channel (the clock of
        its last series), and the time series of each clock that a kept series names.
        When any channel was requested by path, the frame is keyed by the lookup that
        names each requested channel, and by name for each index that the adapter adds,
        or by key when another column has that name.
        A channel named by the text of its key is keyed by its key.
        """
        # The Core can send channels the client has not adapted yet, so purge them.
        items = sorted(
            ((k, s) for k, s in fr.items() if k in self._rank),
            key=lambda item: self._rank[item[0]],
        )
        named = {s.clock for _, s in items if s.clock != 0}
        times = [
            s
            for k, s in fr.items()
            if isinstance(k, channel.Key) and s.clock == k and k in named
        ]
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
        return fr


def _is_frame(data: object) -> bool:
    """Returns whether a write of data can leave out a column that the writer does not
    hold.
    """
    return isinstance(data, (Frame, FramePayload)) or is_dataframe(data)


class WriteFrameAdapter:
    _adapter: dict[str, channel.Key]
    # _extra holds the frame columns that name no channel of the writer, until the next
    # update.
    _extra: set[str]
    _channels: dict[channel.Key, channel.Payload]
    _keys: list[channel.Key]
    _err_on_extra_chans: bool
    _strict_data_types: bool
    _suppress_warnings: bool

    retriever: Retriever
    codec: Codec
    time_groups: list[list[channel.Key]] | None
    time_of: channel.Key | None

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
        self._keys = []
        self._err_on_extra_chans = err_on_extra_chans
        self._strict_data_types = strict_data_types
        self._suppress_warnings = suppress_warnings
        self.codec = Codec()
        self.time_groups = None
        self.time_of = None

    def update(
        self,
        channels: channel.Params,
        *,
        time_groups: Sequence[channel.Params] | None = None,
        time_of: channel.Key | str | channel.Payload | None = None,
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
        results = list({ch.key: ch for ch in found}.values())
        self._adapter = {
            ref: ch.key
            for ch, ref in zip(found, lookups, strict=True)
            if isinstance(ref, str)
        }
        self._channels = {ch.key: ch for ch in results}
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
            out[self._adapt_to_key(k)] = data[k]
        return out

    @property
    def keys(self) -> list[channel.Key]:
        return self._keys

    def is_cached(self, channels_or_data: channel.Params | CrudeFrame[K]) -> bool:
        """Returns False when an adapt of channels_or_data blocks on the Core to
        retrieve a channel.
        """
        return len(self._uncached(channels_or_data)) == 0

    def resolve(
        self,
        channels_or_data: channel.Params | CrudeFrame[K],
        series: CrudeSeries | list[CrudeSeries] | None = None,
    ) -> None:
        """Retrieves the channels that an adapt of the same arguments needs, so that the
        adapt does not block. Can run in a thread.

        :raises: The error of the adapt, if a name is not a channel of the writer.
        """
        for name in self._uncached(channels_or_data):
            if _is_frame(channels_or_data):
                self._writer_key(name)
            else:
                self._adapt_to_key(name)
        # Only the channels of the writer are cached, so the adapt of another one fails.
        if not self.is_cached(channels_or_data):
            self.adapt(channels_or_data, series)

    def _uncached(self, channels_or_data: channel.Params | CrudeFrame[K]) -> list[str]:
        columns = columns_of(channels_or_data)
        if isinstance(columns, (str, channel.Key, channel.Payload)):
            columns = [columns]
        names = [c for c in columns if isinstance(c, str) and c not in self._adapter]
        if len(names) == 0 or not _is_frame(channels_or_data):
            return names
        return [n for n in names if n not in self._extra]

    def _adapt_to_key(self, ch: channel.Payload | channel.Key | str) -> channel.Key:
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

    def _writer_key(self, col: str) -> channel.Key | None:
        """Returns the key of the channel of the writer that col names, or None when col
        names no channel of the writer.
        """
        if col in self._extra:
            return None
        try:
            key = self._adapt_to_key(col)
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
        channels: list[channel.Payload] = []
        extra: set[channel.Key | str] = set()
        for col in frame.channels:
            ch = self._channels.get(col) if isinstance(col, channel.Key) else None
            if ch is None:
                extra.add(col)
            else:
                channels.append(ch)
        if extra:
            raise PathError("keys", ValidationError(f"frame has extra keys {extra}"))

        for i, (ch, series) in enumerate(zip(channels, frame.series, strict=True)):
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
            key = self._adapt_to_key(channels_or_data)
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
            channels: list[channel.Key] = []
            o_series: list[Series] = []
            for i, ch in enumerate(channels_or_data):
                key = self._adapt_to_key(ch)
                channels.append(key)
                o_series.append(self._series(key, series_list[i]))

            return Frame(channels, o_series)

        if isinstance(channels_or_data, FramePayload):
            channels_or_data = Frame(channels_or_data)

        if isinstance(channels_or_data, Frame) or is_dataframe(channels_or_data):
            columns: list[CrudeSeries]
            if isinstance(channels_or_data, Frame):
                cols: list[channel.Key | str] = channels_or_data.channels
                columns = list(channels_or_data.series)
            else:
                cols = list(channels_or_data.columns)
                columns = [channels_or_data[col] for col in cols]
            adapted_channels: list[channel.Key] = []
            adapted_series: list[Series] = []
            for col, column in zip(cols, columns, strict=True):
                col_key = self._writer_key(col) if isinstance(col, str) else col
                if col_key is None:
                    if self._err_on_extra_chans:
                        raise ValidationError(
                            f"Channel '{col}' was not provided in the list of "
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
            dict_channels: list[channel.Key] = []
            dict_series: list[Series] = []
            for k, v in channels_or_data.items():
                key = self._adapt_to_key(k)
                dict_channels.append(key)
                dict_series.append(self._series(key, v))

            return Frame(dict_channels, dict_series)

        raise TypeError(
            f"""Cannot construct frame from {channels_or_data} and {series}"""
        )

    def _series(self, key: channel.Key, data: CrudeSeries) -> Series:
        # Any value is a JSON sample, so its samples alone cannot tell that a column of
        # lists or of mixed values belongs to a JSON channel.
        if not self._is_json(key) or isinstance(data, (Series, MultiSeries, bytes)):
            return Series(data)
        return Series(data, data_type=DataType.JSON)

    def _is_json(self, key: channel.Key) -> bool:
        ch = self._channels.get(key)
        return ch is not None and ch.data_type == DataType.JSON
