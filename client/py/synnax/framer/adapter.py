#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

# On Python 3.15 and later, pandas loads on first use. Older versions ignore this.
__lazy_modules__ = ["pandas"]

import sys
import warnings
from collections.abc import Mapping
from typing import Any, TypeIs

import numpy as np
import pandas as pd

import synnax.channel.payload as channel
from synnax.channel.retrieve import Retriever
from synnax.exceptions import NotFoundError, PathError, ValidationError
from synnax.framer.codec import Codec
from synnax.framer.frame import CrudeFrame, Frame, FramePayload, K, is_dataframe
from synnax.telem import CrudeSeries, DataType, LimitReduction, Reduction, Series
from x.telem import is_crude_series


class ReadFrameAdapter:
    _aligned: bool
    _limited: bool
    _timestamps_included: bool
    _by_name: bool
    _names: dict[channel.Key, str]
    # _columns holds the lookup that names each requested channel, the last one when two
    # name it.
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
        lookups = channel.lookups(channels)
        found = self.retriever.look_up(lookups)
        fetched = list({ch.key: ch for ch in found}.values())
        if self._timestamps_included:
            fetched += self._retrieve_missing_indexes(fetched)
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
        self.keys = [ch.key for ch in fetched]
        self._rank = {}
        for i, key in enumerate(self.keys):
            self._rank.setdefault(key, i)
            self._rank.setdefault(self._column(key), i)

    def _column(self, key: channel.Key) -> channel.Key | str:
        return self._columns.get(key, self._names[key])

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
        its series), and the time series of each clock that a kept series names. When
        any channel was requested by path, the frame is keyed by the lookup that names
        each requested channel, and by name for each index that the adapter adds. A
        channel named by the text of its key is keyed by its key.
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
        indexes: dict[channel.Key, int] = {}
        for k, s in items:
            if not isinstance(k, channel.Key) or k not in self._paired or s.clock == 0:
                continue
            held = indexes.setdefault(k, s.clock)
            if held != s.clock:
                raise ValueError(
                    f"channel {k} has series on clocks {held} and {s.clock}, so its "
                    "samples do not pair with one index"
                )
        fr.indexes.update(indexes)
        for time in times:
            fr._add_time(time)
        return fr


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

    def update(self, channels: channel.Params) -> None:
        lookups = channel.lookups(channels)
        found = self.retriever.look_up(lookups)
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
            if not is_crude_series(series):
                raise ValidationError(
                    f"""
                Received a single channel {kind}
                but multiple series.
                """
                )
            key = self._adapt_to_key(channels_or_data)
            return Frame([key], [self._series(key, series)])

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
        ch = self._channels.get(key)
        if ch is None or not _is_pandas_series(data) or _has_numpy_type(data):
            return Series(data)
        if data.isna().any():
            raise PathError(
                str(key),
                ValidationError(f"Column for channel {ch.name} has blank values."),
            )
        np_dtype = getattr(data.dtype, "numpy_dtype", None)
        if isinstance(np_dtype, np.dtype):
            return Series(data.to_numpy(dtype=np_dtype))
        if ch.data_type.has_np:
            raise PathError(
                str(key),
                ValidationError(
                    f"Column for channel {ch.name} holds {data.dtype} values, but the "
                    + f"channel has data type {ch.data_type}."
                ),
            )
        return Series(data, data_type=ch.data_type)


def _is_pandas_series(value: object) -> TypeIs[pd.Series]:
    return "pandas" in sys.modules and isinstance(value, pd.Series)


# pandas holds text in str and object columns, and integers in nullable dtypes such as
# Int64. A nullable dtype maps to its NumPy dtype. A text or object column takes the
# type of its channel when that type has no NumPy dtype.
def _has_numpy_type(column: pd.Series) -> bool:
    dtype = column.dtype
    if isinstance(dtype, pd.DatetimeTZDtype):
        return True
    return isinstance(dtype, np.dtype) and dtype.kind != "O"
