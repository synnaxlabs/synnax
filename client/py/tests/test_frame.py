#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
import pathlib
import pickle
import subprocess
import sys
import uuid
from collections.abc import Callable
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC
from threading import Barrier, Event
from types import MappingProxyType
from typing import Any
from unittest.mock import Mock

import numpy as np
import pandas as pd
import pytest

import freighter
import synnax as sy
from freighter.mock import MockUnaryClient
from synnax.channel.payload import Payload as ChannelPayload
from synnax.channel.retrieve import Retriever
from synnax.channel.types_gen import RetrieveResponse
from synnax.framer.adapter import (
    ReadChannels,
    ReadFrameAdapter,
    WriteFrameAdapter,
    channels_of_write,
    check_labels_of_write,
    scope_alignments,
)
from synnax.framer.client import Client
from synnax.framer.frame import FramePayload, is_dataframe
from synnax.framer.writer import _authority_request
from synnax.telem import CrudeSeries
from x.strings import random_name


@pytest.mark.framer
@pytest.mark.telem
class TestFrame:
    def test_construction_from_cols_and_series(self) -> None:
        f = sy.Frame(["big", "red", "dog"], [np.array([1, 2, 3]), np.array([4, 5, 6])])
        assert f["big"][0] == 1

    def test_construction_from_tuples(self) -> None:
        """Should accept channels and series as tuples."""
        f = sy.Frame((1, 2), (sy.Series([1, 2]), sy.Series([3, 4])))
        assert f.channels == [1, 2]
        assert list(f[2]) == [3, 4]

    def test_construction_from_dict(self) -> None:
        f = sy.Frame({1: sy.Series([1, 2, 3, 4]), 3: sy.Series([4, 5, 6, 7])})
        assert f[1][0] == 1

    def test_construction_from_mapping(self) -> None:
        """Should keep each channel's series when built from a non-dict mapping."""
        f = sy.Frame(
            MappingProxyType({1: sy.Series([1, 2, 3, 4]), 3: sy.Series([4, 5, 6, 7])})
        )
        assert f.channels == [1, 3]
        assert list(f[1]) == [1, 2, 3, 4]
        assert list(f[3]) == [4, 5, 6, 7]

    def test_construction_from_data_frame(self) -> None:
        f = sy.Frame(
            pd.DataFrame(
                {"big": sy.Series([1, 2, 3, 4]), "dog": sy.Series([4, 5, 6, 7])}
            )
        )
        assert f["dog"][0] == 4

    def test_construction_from_keys_and_series(self) -> None:
        f = sy.Frame({1: sy.Series([1, 2, 3, 4]), 2: sy.Series([4, 5, 6, 7])})
        assert f[1][0] == 1

    def test_construction_from_frame(self) -> None:
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        f2 = sy.Frame(f)
        assert f is not f2
        assert f.series[0] is f2.series[0]

    def test_construction_from_payload(self) -> None:
        pld = FramePayload([1, 2], [sy.Series([1, 2, 3]), sy.Series([4, 5, 6])])
        f = sy.Frame(pld)
        assert f[1][1] == 2

    def test_pandas_interop(self) -> None:
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        mask = f["big"] > 1
        assert len(f[mask]["big"]) == 3

    def test_contains_name(self) -> None:
        """Should return True if the name is in the Frame"""
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        assert "big" in f

    def test_contains_key(self) -> None:
        """Should return True if the key is in the Frame"""
        f = sy.Frame({122: sy.Series([1, 2, 3, 4])})
        assert 122 in f

    def test_not_contains_name(self) -> None:
        """Should return False if the name is not in the Frame"""
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        assert "small" not in f

    def test_get_by_known_name(self) -> None:
        """Should find a key column by the channel name the frame knows."""
        f = sy.Frame({1: sy.Series([1, 2]), 2: sy.Series([3, 4])})
        f.names = {1: "big", 2: "dog"}
        assert list(f["dog"]) == [3, 4]
        assert "dog" in f
        assert "cat" not in f

    def test_get_by_known_key(self) -> None:
        """Should find a name column by the channel key the frame knows."""
        f = sy.Frame({"big": sy.Series([1, 2])})
        f.names = {1: "big"}
        assert list(f[1]) == [1, 2]
        assert 1 in f

    def test_get_by_shared_name(self) -> None:
        """Should raise when two key columns share the name."""
        f = sy.Frame({1: sy.Series([1, 2]), 2: sy.Series([3, 4])})
        f.names = {1: "big", 2: "big"}
        with pytest.raises(sy.MultipleFoundError):
            f["big"]
        assert list(f[2]) == [3, 4]

    def test_get_by_key_with_shared_name(self) -> None:
        """Should not match a name column whose name two channels share."""
        f = sy.Frame([1, "big"], [sy.Series([1, 2]), sy.Series([3, 4])])
        f.names = {1: "big", 2: "big"}
        assert list(f[1]) == [1, 2]

    def test_getitem_missing(self) -> None:
        """Should return an empty MultiSeries for a channel not in the Frame"""
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        assert len(f["small"]) == 0

    def test_get(self) -> None:
        """Should return the series of a channel in the Frame"""
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        series = f.get("big")
        assert series is not None
        assert list(series) == [1, 2, 3, 4]

    def test_get_missing(self) -> None:
        """Should return None for a channel not in the Frame"""
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        assert f.get("small") is None

    def test_get_missing_default(self) -> None:
        """Should return the default for a channel not in the Frame"""
        f = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        default = sy.MultiSeries([sy.Series([5])])
        assert f.get("small", default) is default


def _set_clocks(frame: sy.Frame, clocks: dict[int, int]) -> None:
    """Gives the series of each channel the clock that clocks holds for its key."""
    keys = {name: key for key, name in frame.names.items()}
    for channel, series in frame.items():
        key = channel if isinstance(channel, int) else keys[channel]
        series.clock = clocks[key]


@pytest.mark.framer
@pytest.mark.telem
class TestFrameToDF:
    def test_name_columns(self) -> None:
        """Should use the channel names of a name-keyed frame as the columns."""
        f = sy.Frame({"big": sy.Series([1, 2]), "dog": sy.Series([3, 4])})
        df = f.to_df()
        assert list(df.columns) == ["big", "dog"]
        assert list(df["dog"]) == [3, 4]

    def test_known_names_of_keys(self) -> None:
        """Should use the channel names the frame knows for key columns."""
        f = sy.Frame({1: sy.Series([1, 2]), 2: sy.Series([3, 4])})
        f.names = {1: "big", 2: "dog"}
        df = f.to_df()
        assert list(df.columns) == ["big", "dog"]
        assert list(df["big"]) == [1, 2]

    @pytest.mark.parametrize(
        "values", [[1, None, 2.5], ["a", None, "b"], [{"a": 1}, None, [2]]]
    )
    @pytest.mark.parametrize("timed", [False, True])
    def test_json_column_keeps_samples(self, values: list[Any], timed: bool) -> None:
        """Should keep each JSON sample as is in an object column, with None as
        null, so the column writes back."""
        data = sy.Series(values, data_type=sy.DataType.JSON)
        f = sy.Frame({2: data})
        if timed:
            stamps = sy.Series([1, 2, 3], data_type=sy.DataType.TIMESTAMP)
            f = sy.Frame({1: stamps, 2: data})
            _set_clocks(f, {1: 1, 2: 1})
        f.names = {1: "time", 2: "dog"}
        col = f.to_df()["dog"]
        assert col.dtype == object
        assert col.tolist() == values
        assert list(sy.Series(col, data_type=sy.DataType.JSON)) == values

    @pytest.mark.parametrize("values", [[1, None, 2.5], ["a", None, "b"]])
    def test_frame_of_json_scalars_and_nulls_refused(self, values: list[Any]) -> None:
        """Should refuse a Frame of a to_df JSON column of scalars and nulls, since
        with no channel a null among scalars is a missing value."""
        f = sy.Frame({2: sy.Series(values, data_type=sy.DataType.JSON)})
        f.names = {2: "dog"}
        with pytest.raises(ValueError, match="'dog' has missing values"):
            sy.Frame(f.to_df())

    def test_join_on_alignment(self) -> None:
        """Should place a channel with fewer samples than its index by alignment."""
        stamps = sy.Series(
            [1, 2, 3, 4, 5],
            data_type=sy.DataType.TIMESTAMP,
            alignment=sy.Alignment(2, 10),
        )
        data = sy.Series(
            [7.5, 8.5], data_type=sy.DataType.FLOAT64, alignment=sy.Alignment(2, 12)
        )
        f = sy.Frame({1: stamps, 2: data})
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        df = f.to_df()
        assert list(df.index.astype("int64")) == [1, 2, 3, 4, 5]
        assert df["dog"].isna().tolist() == [True, True, False, False, True]
        assert df["dog"].dropna().tolist() == [7.5, 8.5]

    def test_join_on_alignment_multiple(self) -> None:
        """Should step through alignments by the multiple of a strided series."""
        stamps = sy.Series(
            [1, 2, 3],
            data_type=sy.DataType.TIMESTAMP,
            alignment=sy.Alignment(0, 0),
            alignment_multiple=2,
        )
        data = sy.Series(
            [9.5],
            data_type=sy.DataType.FLOAT64,
            alignment=sy.Alignment(0, 4),
            alignment_multiple=2,
        )
        f = sy.Frame({1: stamps, 2: data})
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        assert f.to_df()["dog"].dropna().index.astype("int64").tolist() == [3]

    def test_backfill_with_a_higher_number(self) -> None:
        """Should stamp each sample in the data's order when a backfill with a higher
        stretch number comes before later data, on an index that holds a sample the
        channel skipped."""
        f = sy.Frame(
            [1, 1, 2, 2],
            [
                sy.Series(
                    [10, 20],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(5, 0),
                ),
                sy.Series(
                    [30, 40],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(2, 0),
                ),
                sy.Series(
                    [1.5, 2.5],
                    data_type=sy.DataType.FLOAT64,
                    alignment=sy.Alignment(5, 0),
                ),
                sy.Series(
                    [4.5], data_type=sy.DataType.FLOAT64, alignment=sy.Alignment(2, 1)
                ),
            ],
        )
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        df = f.to_df()
        assert list(df.index.astype("int64")) == [10, 20, 30, 40]
        dog = df["dog"].dropna()
        assert dog.index.astype("int64").tolist() == [10, 20, 40]
        assert dog.tolist() == [1.5, 2.5, 4.5]

    def test_appended_frames_built_by_hand(self) -> None:
        """Should stamp each sample by its position when frames built by hand, with
        every series at alignment 0, are appended."""
        f = sy.Frame(
            {
                1: sy.Series([10, 20], data_type=sy.DataType.TIMESTAMP),
                2: sy.Series([1.5, 2.5]),
            }
        )
        f.append(
            sy.Frame(
                {
                    1: sy.Series([30, 40], data_type=sy.DataType.TIMESTAMP),
                    2: sy.Series([3.5, 4.5]),
                }
            )
        )
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        df = f.to_df()
        assert list(df.index.astype("int64")) == [10, 20, 30, 40]
        assert df["dog"].tolist() == [1.5, 2.5, 3.5, 4.5]

    def test_series_across_two_index_series(self) -> None:
        """Should stamp a series whose samples span two series of its index."""
        f = sy.Frame(
            [1, 1, 2],
            [
                sy.Series(
                    [1, 2, 3, 4],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(0, 0),
                ),
                sy.Series(
                    [5, 6, 7, 8],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(0, 4),
                ),
                sy.Series(
                    [2.5, 3.5, 4.5, 5.5],
                    data_type=sy.DataType.FLOAT64,
                    alignment=sy.Alignment(0, 2),
                ),
            ],
        )
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        dog = f.to_df()["dog"].dropna()
        assert dog.index.astype("int64").tolist() == [3, 4, 5, 6]
        assert dog.tolist() == [2.5, 3.5, 4.5, 5.5]

    def test_series_into_a_gap_of_its_index(self) -> None:
        """Should fail when a series goes past the end of one series of its index into
        a gap before the next."""
        f = sy.Frame(
            [1, 1, 2],
            [
                sy.Series(
                    [1, 2, 3, 4],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(0, 0),
                ),
                sy.Series(
                    [7, 8],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(0, 6),
                ),
                sy.Series(
                    [2.5, 3.5, 4.5, 5.5],
                    data_type=sy.DataType.FLOAT64,
                    alignment=sy.Alignment(0, 2),
                ),
            ],
        )
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        with pytest.raises(
            ValueError,
            match=r"^A channel has samples at alignments its time does not hold\.$",
        ):
            f.to_df()

    def test_series_past_a_later_overlapping_index_series(self) -> None:
        """Should take the time of a series from an earlier series of its index when a
        later one that overlaps it ends first."""
        f = sy.Frame(
            [1, 1, 2],
            [
                sy.Series(
                    [10, 20, 30, 40],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(0, 0),
                ),
                sy.Series(
                    [30],
                    data_type=sy.DataType.TIMESTAMP,
                    alignment=sy.Alignment(0, 2),
                ),
                sy.Series(
                    [4.5],
                    data_type=sy.DataType.FLOAT64,
                    alignment=sy.Alignment(0, 3),
                ),
            ],
        )
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        dog = f.to_df()["dog"].dropna()
        assert dog.index.astype("int64").tolist() == [40]
        assert dog.tolist() == [4.5]

    def test_equal_lengths_at_other_alignments(self) -> None:
        """Should fail when equal length series are at different alignments."""
        stamps = sy.Series(
            [18, 19, 20],
            data_type=sy.DataType.TIMESTAMP,
            alignment=sy.Alignment(0, 17),
        )
        data = sy.Series(
            [1.5, 2.5, 3.5],
            data_type=sy.DataType.FLOAT64,
            alignment=sy.Alignment(0, 0),
        )
        f = sy.Frame({1: stamps, 2: data})
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        with pytest.raises(ValueError, match="alignments"):
            f.to_df()

    def test_alignment_outside_index(self) -> None:
        """Should fail when a channel has a sample its index does not hold."""
        stamps = sy.Series(
            [1, 2, 3], data_type=sy.DataType.TIMESTAMP, alignment=sy.Alignment(0, 0)
        )
        data = sy.Series(
            [9.5], data_type=sy.DataType.FLOAT64, alignment=sy.Alignment(1, 0)
        )
        f = sy.Frame({1: stamps, 2: data})
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        with pytest.raises(ValueError, match="alignments"):
            f.to_df()

    def test_widen_across_types(self) -> None:
        """Should widen a channel that holds two data types into one column."""
        stamps = sy.Series(
            [1, 2, 3], data_type=sy.DataType.TIMESTAMP, alignment=sy.Alignment(0, 0)
        )
        old = sy.Series(
            [1, 2], data_type=sy.DataType.INT16, alignment=sy.Alignment(0, 0)
        )
        new = sy.Series(
            [2.5], data_type=sy.DataType.FLOAT32, alignment=sy.Alignment(0, 2)
        )
        f = sy.Frame([1, 2, 2], [stamps, old, new])
        f.names = {1: "time", 2: "dog"}
        _set_clocks(f, {1: 1, 2: 1})
        df = f.to_df()
        assert df["dog"].dtype == np.float32
        assert df["dog"].tolist() == [1, 2, 2.5]
        assert [s.data_type for s in f[2].series] == [
            sy.DataType.INT16,
            sy.DataType.FLOAT32,
        ]

    def test_text_against_numbers(self) -> None:
        """Should fail when a channel holds text and numbers."""
        f = sy.Frame([2, 2], [sy.Series(["a"]), sy.Series([1.5])])
        with pytest.raises(
            TypeError, match=r"^cannot widen string and float64 into one data type$"
        ):
            f.to_df()

    def test_key_fallback(self) -> None:
        """Should use the channel key when the frame does not know the name."""
        f = sy.Frame({1: sy.Series([1, 2]), 2: sy.Series([3, 4])})
        f.names = {2: "dog"}
        assert list(f.to_df().columns) == [1, "dog"]

    def test_shared_name_uses_keys(self) -> None:
        """Should use the channel keys for channels that share a name."""
        f = sy.Frame(
            {1: sy.Series([1]), 2: sy.Series([2]), 3: sy.Series([3])},
        )
        f.names = {1: "big", 2: "big", 3: "dog"}
        df = f.to_df()
        assert list(df) == [1, 2, "dog"]
        assert list(df[2]) == [2]

    def test_channel_order(self) -> None:
        """Should order the columns by the first appearance of each channel."""
        f = sy.Frame(
            [30, 10, 20, 10],
            [
                sy.Series([1, 2]),
                sy.Series([3]),
                sy.Series([5, 6]),
                sy.Series([4]),
            ],
        )
        df = f.to_df()
        assert list(df) == [30, 10, 20]
        assert list(df[10]) == [3, 4]

    def test_append_merges_names(self) -> None:
        """Should keep the channel names of an appended frame."""
        f = sy.Frame()
        other = sy.Frame({1: sy.Series([1, 2])})
        other.names = {1: "big"}
        f.append(other)
        assert list(f.to_df().columns) == ["big"]

    def test_range_index_without_time(self) -> None:
        """Should use a RangeIndex when the frame does not hold the time."""
        f = sy.Frame({1: sy.Series([1, 2]), 2: sy.Series([3, 4])})
        _set_clocks(f, {1: 3, 2: 3})
        assert isinstance(f.to_df().index, pd.RangeIndex)

    def test_range_index_with_one_untimed_channel(self) -> None:
        """Should use a RangeIndex for the whole frame when one series has no clock."""
        f = sy.Frame({1: sy.Series([10, 20]), 2: sy.Series([1.5]), 3: sy.Series([2.5])})
        _set_clocks(f, {1: 1, 2: 1, 3: 0})
        df = f.to_df()
        assert isinstance(df.index, pd.RangeIndex)
        assert df.columns.equals(pd.Index([1, 2, 3]))

    def test_time_with_no_clock(self) -> None:
        """Should take the time of a channel from the channel that its clock names, when
        that one names no clock."""
        f = sy.Frame({1: sy.Series([10, 20]), 2: sy.Series([1.5, 2.5])})
        _set_clocks(f, {1: 0, 2: 1})
        df = f.to_df()
        assert df.index.astype("int64").tolist() == [10, 20]
        assert df.columns.equals(pd.Index([2]))

    def test_empty_frame(self) -> None:
        """Should convert an empty frame to an empty DataFrame."""
        df = sy.Frame().to_df()
        assert df.empty
        assert list(df.columns) == []

    def test_same_index(self) -> None:
        """Should index the DataFrame by the UTC timestamps of a shared index."""
        start = sy.Timestamp(sy.TimeSpan.SECOND)
        end = sy.Timestamp(2 * sy.TimeSpan.SECOND)
        f = sy.Frame(
            [1, 2],
            [
                sy.Series([start, end], data_type=sy.DataType.TIMESTAMP),
                sy.Series([1.5, 2.5]),
            ],
        )
        f.names = {1: "time", 2: "pressure"}
        _set_clocks(f, {1: 1, 2: 1})
        df = f.to_df()
        assert list(df.index) == [start.datetime(UTC), end.datetime(UTC)]
        assert df.index.name == "time"
        assert list(df.columns) == ["pressure"]
        assert list(df["pressure"]) == [1.5, 2.5]

    def test_name_keyed_frame(self) -> None:
        """Should find the time of a frame keyed by channel name."""
        f = sy.Frame(
            ["time", "pressure"],
            [
                sy.Series([10, 20], data_type=sy.DataType.TIMESTAMP),
                sy.Series([1.5, 2.5]),
            ],
        )
        f.names = {1: "time", 2: "pressure"}
        _set_clocks(f, {1: 1, 2: 1})
        assert list(f.to_df().index) == list(
            pd.to_datetime([10, 20], unit="ns", utc=True)
        )

    def test_different_indexes(self) -> None:
        """Should join channels on different indexes into one sorted time index with
        blanks where a channel has no sample."""
        f = sy.Frame(
            [1, 2, 3, 4],
            [
                sy.Series([10, 30], data_type=sy.DataType.TIMESTAMP),
                sy.Series([1.5, 3.5]),
                sy.Series([20, 30], data_type=sy.DataType.TIMESTAMP),
                sy.Series([2.0, 3.0], data_type=sy.DataType.FLOAT32),
            ],
        )
        f.names = {1: "time", 2: "a", 3: "b_time", 4: "b"}
        _set_clocks(f, {1: 1, 2: 1, 3: 3, 4: 3})
        df = f.to_df()
        assert list(df.index) == list(pd.to_datetime([10, 20, 30], unit="ns", utc=True))
        assert df["a"].tolist()[0] == 1.5
        assert np.isnan(df["a"].iloc[1])
        assert np.isnan(df["b"].iloc[0])
        assert df["b"].iloc[2] == 3.0
        assert df.index.name == "time"
        assert list(df.columns) == ["a", "b"]

    def test_index_only_frame(self) -> None:
        """Should give no columns, and an index named time, for a frame that holds only
        the channel of a clock."""
        f = sy.Frame([1], [sy.Series([10, 20], data_type=sy.DataType.TIMESTAMP)])
        f.names = {1: "stamps"}
        _set_clocks(f, {1: 1})
        df = f.to_df()
        assert list(df.columns) == []
        assert df.index.name == "time"
        assert len(df) == 2

    def test_large_integers_with_blanks(self) -> None:
        """Should keep integers above 2^53 exact in a column with blanks."""
        big = 2**60 + 1
        f = sy.Frame(
            [1, 2, 3, 4],
            [
                sy.Series([10, 20], data_type=sy.DataType.TIMESTAMP),
                sy.Series([big, 2], data_type=sy.DataType.INT64),
                sy.Series([15], data_type=sy.DataType.TIMESTAMP),
                sy.Series([7], data_type=sy.DataType.UINT32),
            ],
        )
        _set_clocks(f, {1: 1, 2: 1, 3: 3, 4: 3})
        df = f.to_df()
        assert df[2].dtype == pd.Int64Dtype()
        assert df[2].iloc[0] == big
        assert df[2].isna().tolist() == [False, True, False]
        assert df[4].dtype == pd.UInt32Dtype()
        assert df[4].iloc[1] == 7

    def test_string_and_json_columns(self) -> None:
        """Should convert string and JSON channels to object columns."""
        f = sy.Frame(
            [1, 2, 3, 4],
            [
                sy.Series([10, 20], data_type=sy.DataType.TIMESTAMP),
                sy.Series(["on", "off"]),
                sy.Series([15], data_type=sy.DataType.TIMESTAMP),
                sy.Series([{"k": 1}]),
            ],
        )
        _set_clocks(f, {1: 1, 2: 1, 3: 3, 4: 3})
        df = f.to_df()
        assert df[2].tolist()[0] == "on"
        assert df[2].tolist()[2] == "off"
        assert pd.isna(df[2].iloc[1])
        assert df[4].iloc[1] == {"k": 1}

    def test_empty_string_column(self) -> None:
        """Should convert an empty string channel to an empty column."""
        f = sy.Frame(
            [1, 2],
            [
                sy.Series([], data_type=sy.DataType.TIMESTAMP),
                sy.Series([], data_type=sy.DataType.STRING),
            ],
        )
        _set_clocks(f, {1: 1, 2: 1})
        assert list(f.to_df()[2]) == []
        assert list(sy.Frame([2], [f.series[1]]).to_df()[2]) == []

    def test_mask_on_one_index(self) -> None:
        """Should select rows with a mask built from a channel on one index."""
        f = sy.Frame(
            [1, 2],
            [
                sy.Series([10, 20], data_type=sy.DataType.TIMESTAMP),
                sy.Series([1.5, 2.5]),
            ],
        )
        _set_clocks(f, {1: 1, 2: 1})
        assert list(f[f[2] > 2][2]) == [2.5]

    def test_mask_on_joined_rows(self) -> None:
        """Should take a mask with one value for each joined row."""
        f = sy.Frame(
            [1, 2, 3, 4],
            [
                sy.Series([10, 30], data_type=sy.DataType.TIMESTAMP),
                sy.Series([1.5, 3.5]),
                sy.Series([20, 30], data_type=sy.DataType.TIMESTAMP),
                sy.Series([2.0, 3.0]),
            ],
        )
        _set_clocks(f, {1: 1, 2: 1, 3: 3, 4: 3})
        assert list(f[f.to_df()[4].to_numpy() > 2.5][2]) == [3.5]
        with pytest.raises(ValueError, match="wrong length"):
            f[f[2] > 2]

    def test_string_columns_without_indexes(self) -> None:
        """Should convert string channels when the frame does not hold indexes."""
        f = sy.Frame({"a": sy.Series(["x", "y"])})
        assert list(f.to_df()["a"]) == ["x", "y"]


@pytest.mark.framer
class TestWriteFrameAdapter:
    @pytest.mark.parametrize(
        ("channels", "series"),
        [([1], [1, 2, 3]), ([1, 2], [[1], [2], [3]]), ([1, 2], [1, 2, 3])],
    )
    def test_refuse_more_series_than_channels(
        self, channels: list[int], series: list[Any]
    ) -> None:
        """Should refuse series that no channel takes, not drop their samples."""
        adapter = WriteFrameAdapter(retriever=Retriever(client=MockUnaryClient()))
        with pytest.raises(sy.ValidationError, match="series"):
            adapter._adapt(channels, series)

    @pytest.fixture(scope="class")
    @classmethod
    def adapter(cls, client: sy.Synnax) -> tuple[WriteFrameAdapter, sy.Channel]:
        ch = client.channels.create(
            name=f"test_{random_name()}",
            leaseholder=1,
            virtual=True,
            data_type=sy.DataType.FLOAT64,
        )
        adapter = WriteFrameAdapter(retriever=client.channels._retriever)
        adapter.update(ch.name)

        return adapter, ch

    def test_adapt_a_path_column_of_a_writer_opened_by_key(
        self, client: sy.Synnax
    ) -> None:
        """Should key a column by a path that names a channel of a writer opened by
        key, and refuse a column that names no channel of the writer.
        """
        g = client.groups.create(f"test_{random_name()}", scope="channel")
        ch = client.channels.create(
            name=f"test_{random_name()}",
            virtual=True,
            data_type=sy.DataType.FLOAT64,
            group=g.key,
        )
        write_adapter = WriteFrameAdapter(retriever=client.channels._retriever)
        write_adapter.update(ch.key)
        series = sy.Series([1.0], data_type=sy.DataType.FLOAT64)
        path = f"{g.name}.{ch.name}"
        assert write_adapter.adapt(sy.Frame([path], [series])).channels == [ch.key]
        for col in (ch.name, f"test_{random_name()}"):
            with pytest.raises(sy.ValidationError, match="was not provided"):
                write_adapter.adapt(sy.Frame([col], [series]))

    def test_adaptation_of_keys_frame(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt of a Frame keyed by channel key."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(
            sy.Frame([ch.key], [sy.Series([1, 2, 3], data_type=sy.DataType.FLOAT64)])
        )
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_names_frame(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt of a Frame keyed by channel name."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(
            sy.Frame([ch.name], [sy.Series([1, 2, 3], data_type=sy.DataType.FLOAT64)])
        )
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_name_series(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a first argument of a channel name and a second
        argument of a series."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(
            ch.name, sy.Series([1, 2, 3], data_type=sy.DataType.FLOAT64)
        )
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_name_float(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a first argument of a channel name and a second
        argument of a float."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(ch.name, 1.0)
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_name_int(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a first argument of a channel name and a second
        argument of an int."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(ch.name, 1)
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_names_series(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a first argument of a channel name and a second
        argument of a series."""
        write_adapter, ch = adapter
        series: list[CrudeSeries] = [
            sy.Series([1, 2, 3], data_type=sy.DataType.FLOAT64)
        ]
        o = write_adapter.adapt([ch.name], series)
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_dict_series(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a dict of channel names to series."""
        write_adapter, ch = adapter
        o = write_adapter.adapt({ch.name: sy.Series([1, 2, 3])})
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_non_dict_mapping(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should adapt a non-dict mapping of channel names to series."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(MappingProxyType({ch.name: [1.0, 2.0]}))
        assert o.channels == [ch.key]
        assert list(o.series[0]) == [1.0, 2.0]

    @pytest.fixture(scope="class")
    @classmethod
    def pandas_channels(cls, client: sy.Synnax) -> dict[sy.DataType, sy.Channel]:
        return {
            dt: client.channels.create(
                name=f"test_{random_name()}", virtual=True, data_type=dt
            )
            for dt in (
                sy.DataType.STRING,
                sy.DataType.JSON,
                sy.DataType.UUID,
                sy.DataType.INT64,
                sy.DataType.FLOAT32,
            )
        }

    @pytest.fixture(scope="class")
    @classmethod
    def pandas_adapters(
        cls, client: sy.Synnax, pandas_channels: dict[sy.DataType, sy.Channel]
    ) -> dict[bool, WriteFrameAdapter]:
        adapters: dict[bool, WriteFrameAdapter] = {}
        for strict in (False, True):
            adapter = WriteFrameAdapter(
                retriever=client.channels._retriever, strict_data_types=strict
            )
            adapter.update([ch.key for ch in pandas_channels.values()])
            adapters[strict] = adapter
        return adapters

    @pytest.mark.parametrize("dtype", ["str", "string", "object"])
    def test_adapt_pandas_text_column(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
        dtype: str,
    ) -> None:
        """Should give a pandas text column the type of its STRING channel through
        each way of passing a column."""
        ch = pandas_channels[sy.DataType.STRING]
        adapter = pandas_adapters[True]
        col = pd.Series(["hello", "world"], dtype=dtype)
        cols: list[CrudeSeries] = [col]
        frames = [
            adapter.adapt(pd.DataFrame({ch.name: col})),
            adapter.adapt({ch.key: col}),
            adapter.adapt([ch.key], cols),
            adapter.adapt(ch.key, col),
        ]
        for f in frames:
            assert f.series[0].data_type == sy.DataType.STRING
            assert list(f.series[0]) == ["hello", "world"]

    def test_adapt_pandas_object_column_to_json(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should give a pandas object column the type of its JSON channel."""
        ch = pandas_channels[sy.DataType.JSON]
        adapter = pandas_adapters[False]
        col = pd.Series([{"a": 1}, {"b": 2}], dtype="object")
        f = adapter.adapt({ch.key: col})
        assert f.series[0].data_type == sy.DataType.JSON
        assert list(f.series[0]) == [{"a": 1}, {"b": 2}]

    @pytest.mark.parametrize(
        "values",
        [
            [[1, 2], [3]],
            [1, {"a": 1}],
            [{"a": 1}, "s"],
            [{"a": 1}, None],
            [[1, 2], None],
        ],
    )
    def test_adapt_non_object_json_samples(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
        values: list[Any],
    ) -> None:
        """Should give JSON samples that are not all objects the type of their JSON
        channel through each way of passing a column."""
        ch = pandas_channels[sy.DataType.JSON]
        adapter = pandas_adapters[True]
        col = pd.Series(values, dtype="object")
        cols: list[CrudeSeries] = [col]
        frames = [
            adapter.adapt(pd.DataFrame({ch.name: col})),
            adapter.adapt(sy.Frame(pd.DataFrame({ch.name: col}))),
            adapter.adapt({ch.key: col}),
            adapter.adapt({ch.key: values}),
            adapter.adapt(sy.Frame({ch.key: col.to_numpy()})),
            adapter.adapt([ch.key], cols),
            adapter.adapt(ch.key, col),
            adapter.adapt(ch.key, values),
        ]
        for f in frames:
            assert f.series[0].data_type == sy.DataType.JSON
            assert list(f.series[0]) == values

    def test_refuse_list_of_lists_for_single_non_json_channel(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should read a list of lists for one channel that is not JSON as several
        series and refuse it."""
        ch = pandas_channels[sy.DataType.INT64]
        values: list[CrudeSeries] = [[1, 2], [3]]
        with pytest.raises(sy.ValidationError, match="multiple series"):
            pandas_adapters[False].adapt(ch.key, values)

    @pytest.mark.parametrize("value", [float("nan"), float("inf")])
    def test_refuse_nan_and_infinity_for_json_channel(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
        value: float,
    ) -> None:
        """Should refuse NaN and infinity in a float column for a JSON channel."""
        ch = pandas_channels[sy.DataType.JSON]
        with pytest.raises(ValueError, match="NaN or infinity"):
            pandas_adapters[False].adapt(pd.DataFrame({ch.name: [1.0, value]}))

    def test_adapt_pandas_object_column_to_uuid(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should give a pandas object column of UUIDs the type of its UUID channel."""
        ch = pandas_channels[sy.DataType.UUID]
        values = [uuid.uuid4(), uuid.uuid4()]
        f = pandas_adapters[True].adapt({ch.key: pd.Series(values, dtype="object")})
        assert f.series[0].data_type == sy.DataType.UUID
        assert list(f.series[0]) == values

    def test_adapt_pandas_nullable_integer_column(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should convert a pandas nullable integer column to its NumPy type."""
        ch = pandas_channels[sy.DataType.INT64]
        adapter = pandas_adapters[True]
        f = adapter.adapt({ch.key: pd.Series([1, 2], dtype="Int64")})
        assert f.series[0].data_type == sy.DataType.INT64
        assert list(f.series[0]) == [1, 2]

    @pytest.mark.parametrize(
        ("dtype", "data_type", "values"),
        [
            ("str", sy.DataType.STRING, ["a", None]),
            ("string", sy.DataType.STRING, ["a", None]),
            ("object", sy.DataType.STRING, ["a", None]),
            ("object", sy.DataType.JSON, ["a", np.nan]),
            ("Int64", sy.DataType.INT64, [1, None]),
        ],
    )
    def test_refuse_pandas_column_with_missing_values(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
        dtype: str,
        data_type: sy.DataType,
        values: list[Any],
    ) -> None:
        """Should refuse a pandas column with missing values and name its column. None
        is a JSON null, so a JSON column is missing a value only where it holds NaN."""
        ch = pandas_channels[data_type]
        adapter = pandas_adapters[False]
        col = pd.Series(values, dtype=dtype)
        with pytest.raises(ValueError, match=f"'{ch.name}' has missing values"):
            adapter.adapt(pd.DataFrame({ch.name: col}))

    @pytest.mark.parametrize(
        ("data_type", "values"),
        [
            (sy.DataType.FLOAT32, [1.0, np.nan]),
            (sy.DataType.INT64, [pd.Timestamp("2026-01-01"), pd.NaT]),
        ],
    )
    def test_refuse_dataframe_with_blank_cell(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
        data_type: sy.DataType,
        values: Any,
    ) -> None:
        """Should refuse a blank in a column with a NumPy dtype and name the column."""
        ch = pandas_channels[data_type]
        df = pd.DataFrame({ch.name: values})
        with pytest.raises(ValueError, match=f"'{ch.name}' has missing values"):
            pandas_adapters[False].adapt(df)

    @pytest.mark.parametrize(
        "values",
        [
            [1.0, np.nan],
            [pd.Timestamp("2026-01-01"), pd.NaT],
            [pd.Timestamp("2026-01-01", tz="UTC"), pd.NaT],
        ],
    )
    def test_refuse_frame_of_dataframe_with_blank_cell(self, values: Any) -> None:
        """Should refuse a blank when a Frame is built from a DataFrame, so a write of
        the Frame cannot store it, and name the column."""
        with pytest.raises(ValueError, match="'pressure' has missing values"):
            sy.Frame(pd.DataFrame({"pressure": values}))

    def test_adapt_frame_read_with_nan(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should keep a NaN sample that the Core sent, in the frame of a read, in its
        DataFrame, and in a write of the frame."""
        ch = pandas_channels[sy.DataType.FLOAT32]
        data = sy.Series([1.0, np.nan], data_type=sy.DataType.FLOAT32)
        read = sy.Frame(FramePayload(keys=[ch.key], series=[data]))
        np.testing.assert_array_equal(read[ch.key].to_numpy(), [1.0, np.nan])
        np.testing.assert_array_equal(read.to_df()[ch.key], [1.0, np.nan])
        written = pandas_adapters[False].adapt(read)
        np.testing.assert_array_equal(written.series[0].to_numpy(), [1.0, np.nan])

    def test_adapt_nan_in_mapping(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should keep a NaN sample of a mapping, where it is not a blank cell."""
        ch = pandas_channels[sy.DataType.FLOAT32]
        f = pandas_adapters[False].adapt({ch.key: pd.Series([1.0, np.nan])})
        np.testing.assert_array_equal(f.series[0].to_numpy(), [1.0, np.nan])

    def test_refuse_pandas_column_of_other_type_when_strict(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should refuse a nullable integer column for a FLOAT32 channel when strict,
        and convert it otherwise."""
        ch = pandas_channels[sy.DataType.FLOAT32]
        col = pd.Series([1, 2], dtype="Int64")
        with pytest.raises(sy.ValidationError, match="does not match"):
            pandas_adapters[True].adapt({ch.key: col})
        f = pandas_adapters[False].adapt({ch.key: col})
        assert f.series[0].data_type == sy.DataType.FLOAT32
        assert list(f.series[0]) == [1.0, 2.0]

    def test_refuse_pandas_text_column_for_fixed_channel(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should refuse a pandas text column for a channel of a fixed density type."""
        ch = pandas_channels[sy.DataType.INT64]
        adapter = pandas_adapters[False]
        with pytest.raises(TypeError, match="Cannot convert a string series"):
            adapter.adapt({ch.key: pd.Series(["1", "2"], dtype="string")})

    def test_adapt_pandas_text_column_to_json(
        self,
        pandas_channels: dict[sy.DataType, sy.Channel],
        pandas_adapters: dict[bool, WriteFrameAdapter],
    ) -> None:
        """Should convert a pandas text column to JSON strings for a JSON channel."""
        ch = pandas_channels[sy.DataType.JSON]
        col = pd.Series(["a", "b"], dtype="string")
        f = pandas_adapters[False].adapt(sy.Frame({ch.key: col}))
        assert f.series[0].data_type == sy.DataType.JSON
        assert list(f.series[0]) == ["a", "b"]

    def test_adaptation_of_dict_float(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a dict of channel names to floats."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(
            {
                ch.name: 1.0,
            }
        )
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_dict_timestamp(self, client: sy.Synnax) -> None:
        """It should correctly adapt a dict of channel names to timestamps."""
        ch = client.channels.create(
            sy.Channel(
                name=f"test_{random_name()}",
                virtual=True,
                data_type=sy.DataType.TIMESTAMP,
            )
        )
        adapter = WriteFrameAdapter(retriever=client.channels._retriever)
        adapter.update(ch.key)
        o = adapter.adapt({ch.name: sy.Timestamp.now()})
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.TIMESTAMP

    def test_adaptation_of_channel_dict(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a dict of channels to series."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(
            {
                ch: 1.0,
            }
        )
        assert len(o.channels) == 1
        assert len(o.series) == 1
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_channel_payload(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """It should correctly adapt a FramePayload keyed by channel key."""
        write_adapter, ch = adapter
        o = write_adapter.adapt(ch, sy.Timestamp.now())
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64

    def test_adaptation_of_multiple_payloads(
        self,
        adapter: tuple[WriteFrameAdapter, sy.Channel],
    ) -> None:
        """Should correctly adapt multiple channels and a single list of values"""
        write_adapter, ch = adapter
        o = write_adapter.adapt([ch], [1.0])
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64
        assert o.series[0][0] == 1.0

    def test_adaptation_of_list(
        self,
        adapter: tuple[WriteFrameAdapter, sy.Channel],
    ) -> None:
        """Should correctly adapt a channel and a list of values"""
        write_adapter, ch = adapter
        o = write_adapter.adapt(ch, [1.0, 2.0, 3.0])
        assert o.channels[0] == ch.key
        assert o.series[0].data_type == sy.DataType.FLOAT64
        assert len(o.series[0]) == 3

    def test_adaptation_of_multiple_series_and_single_payload(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a validation error when there are more series than channels"""
        write_adapter, ch = adapter
        with pytest.raises(sy.ValidationError, match="but multiple series"):
            series: list[CrudeSeries] = [[1.0, 2.0, 3.0], [4.0, 5.0, 6.0]]
            write_adapter.adapt(ch, series)

    def test_adaptation_of_one_series_in_a_list_and_single_payload(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a validation error when one channel gets a list holding a
        series"""
        write_adapter, ch = adapter
        series: list[CrudeSeries] = [sy.Series([1.0, 2.0])]
        with pytest.raises(sy.ValidationError, match="but multiple series"):
            write_adapter.adapt(ch, series)

    def test_adaptation_of_single_channel_and_no_data(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a validation error when there are no series"""
        write_adapter, ch = adapter
        with pytest.raises(sy.ValidationError, match="but no data"):
            write_adapter.adapt(ch)

    def test_adaptation_of_multiple_channels_and_no_data(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a validation error when there are no series"""
        write_adapter, ch = adapter
        with pytest.raises(
            sy.ValidationError, match="Received 2 channels but no series"
        ):
            write_adapter.adapt([ch, ch])

    def test_mismatch_of_channels_and_series_length(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a validation error when there are more channels than series"""
        write_adapter, ch = adapter
        with pytest.raises(
            sy.ValidationError, match="Received 2 channels but 1 series"
        ):
            write_adapter.adapt([ch, ch], [1.0])

    def test_validation_error_when_frame_with_nonexistent_channel_name_is_adapted(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a validation error when a Frame with a nonexistent channel
        key is adapted
        """
        write_adapter, _ = adapter
        with pytest.raises(
            sy.ValidationError, match="Channel 'caramela' was not provided"
        ):
            write_adapter.adapt(
                sy.Frame(
                    ["caramela"], [sy.Series([1, 2, 3], data_type=sy.DataType.FLOAT64)]
                )
            )

    def test_type_error_when_invalid_value_is_adapted(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a type error when an invalid value is adapted"""
        write_adapter, _ = adapter
        invalid: Any = Exception("Invalid value")
        with pytest.raises(TypeError):
            write_adapter.adapt(invalid)

    def test_adapt_dict_keys(
        self, adapter: tuple[WriteFrameAdapter, sy.Channel]
    ) -> None:
        """Should raise a type error when an invalid value is adapted"""
        write_adapter, ch = adapter
        adapted = write_adapter.adapt_dict_keys({ch.name: 123})
        assert adapted[ch.key] == 123

    @staticmethod
    def digits_adapter(*channels: sy.channel.Payload) -> WriteFrameAdapter:
        """Opens an adapter by key on channels, with a retriever that knows no path."""

        class Retriever:
            def look_up(self, refs: sy.channel.Params) -> list[sy.channel.Payload]:
                by_key = {ch.key: ch for ch in channels}
                lookups = sy.channel.lookups(refs)
                if any(isinstance(r, str) for r in lookups):
                    raise sy.NotFoundError(f"{refs} does not exist")
                return [by_key[r] for r in lookups if isinstance(r, int)]

        retriever: Any = Retriever()
        adapter = WriteFrameAdapter(retriever=retriever)
        adapter.update([ch.key for ch in channels])
        return adapter

    @staticmethod
    def float_channel(key: int, name: str) -> sy.channel.Payload:
        return sy.channel.Payload(
            key=key, name=name, data_type=sy.DataType.FLOAT64, virtual=True
        )

    @pytest.mark.parametrize(("key", "name"), [(65538, "65539"), (65539, "other")])
    @pytest.mark.parametrize("table", [False, True])
    def test_adapt_record_label_of_digits(
        self, key: int, name: str, table: bool
    ) -> None:
        """Should read a record label of digits as the name of a channel of the writer
        first, and as a key when no channel of the writer has the name.
        """
        adapter = self.digits_adapter(self.float_channel(key, name))
        record: Any = {"65539": [1.0]}
        if table:
            record = pd.DataFrame(record)
        assert adapter.is_cached(record, is_write=True)
        assert adapter.adapt(record).channels == [key]
        if not table:
            assert adapter.adapt_dict_keys({"65539": 3}) == {key: 3}

    @pytest.mark.parametrize("table", [False, True])
    def test_adapt_record_label_of_two_channels(self, table: bool) -> None:
        """Should refuse a record label that is the name of one channel of the writer
        and the key of another, and accept the key as a number.
        """
        adapter = self.digits_adapter(
            self.float_channel(65538, "65539"), self.float_channel(65539, "other")
        )
        record: Any = {"65539": [1.0]}
        by_key: Any = {65539: [1.0]}
        if table:
            record, by_key = pd.DataFrame(record), pd.DataFrame(by_key)
        with pytest.raises(
            sy.ValidationError,
            match="65539 is the name of channel 65538 and the key of channel other",
        ):
            adapter.adapt(record)
        assert adapter.adapt(by_key).channels == [65539]

    def test_adapt_frame_label_of_two_channels(self) -> None:
        """Should refuse a string label of a frame that is the name of one channel of
        the writer and the key of another, and accept the key as a number.
        """
        adapter = self.digits_adapter(
            self.float_channel(65538, "65539"), self.float_channel(65539, "other")
        )
        with pytest.raises(
            sy.ValidationError,
            match="65539 is the name of channel 65538 and the key of channel other",
        ):
            adapter.adapt(sy.Frame({"65539": sy.Series([1.0])}))
        assert adapter.adapt(sy.Frame({65539: sy.Series([1.0])})).channels == [65539]
        assert adapter.adapt("65539", sy.Series([1.0])).channels == [65538]
        alone = self.digits_adapter(self.float_channel(65538, "65539"))
        assert alone.adapt(sy.Frame({"65539": sy.Series([1.0])})).channels == [65538]

    @pytest.mark.parametrize("form", [dict, pd.DataFrame, sy.Frame])
    def test_check_labels_of_write(self, form: Callable[[Any], Any]) -> None:
        """Should refuse a label of digits that is the name of a channel with another
        key, and accept the key as a number or the name in a list.
        """

        class Named:
            def __init__(self) -> None:
                self.requests: list[list[str]] = []

            def top_level(self, names: list[str]) -> list[sy.channel.Payload]:
                self.requests.append(names)
                channels = [
                    TestWriteFrameAdapter.float_channel(65538, "1048580"),
                    TestWriteFrameAdapter.float_channel(1048590, "1048590"),
                ]
                return [ch for ch in channels if ch.name in names]

        retriever: Any = Named()
        with pytest.raises(
            sy.ValidationError,
            match="1048580 is the name of channel 65538, and also reads as the key",
        ):
            check_labels_of_write(retriever, form({"1048580": [1.0], "2024": [1.0]}))
        check_labels_of_write(retriever, form({"1048590": [1.0]}))
        check_labels_of_write(retriever, form({"1048600": [1.0]}))
        assert retriever.requests == [["1048580"], ["1048590"], ["1048600"]]
        check_labels_of_write(retriever, form({1048580: [1.0], "2024": [1.0]}))
        check_labels_of_write(retriever, ["1048580"])
        check_labels_of_write(retriever, "1048580")
        assert len(retriever.requests) == 3

    def test_authority_of_one_channel_named_by_digits(self) -> None:
        """Should read a single string of digits as a name, also when it is the key of
        another channel of the writer.
        """
        adapter = self.digits_adapter(
            self.float_channel(65538, "65539"), self.float_channel(65539, "other")
        )
        req = _authority_request(adapter, "65539", 200)
        assert req.config is not None
        assert req.config.keys == [65538]

    def test_adapt_extra_table_column_of_digits(self) -> None:
        """Should leave out a table column of digits that names no channel of the
        writer, or refuse it when the writer refuses extra columns.
        """
        adapter = self.digits_adapter(self.float_channel(65538, "pressure"))
        table = pd.DataFrame({"65538": [1.0], "2024": [2.0]})
        with pytest.raises(sy.ValidationError, match="Channel '2024' was not provided"):
            adapter.adapt(table)
        adapter._err_on_extra_chans = False
        assert adapter.adapt(table).channels == [65538]

    @pytest.mark.parametrize(
        ("data", "want"),
        [
            ({"1048576": [1]}, [1048576]),
            (pd.DataFrame({"1048576": [1]}), [1048576]),
            ({"1048575": [1], "2024": [1]}, ["1048575", "2024"]),
            ({"0": [1]}, [0]),
            ({"4294967296": [1]}, ["4294967296"]),
            (["65539"], ["65539"]),
            ("65539", ["65539"]),
        ],
    )
    def test_channels_of_write_with_digits(self, data: Any, want: list[Any]) -> None:
        """Should open a write on a key for a record label of digits that can be a key,
        and on a path for any other string.
        """
        assert channels_of_write(data) == want

    @staticmethod
    def one_shot_client(*channels: sy.channel.Payload) -> tuple[Client, Any]:
        """Returns a client over channels, and the mock transport of its writers."""

        class Retriever:
            def look_up(self, refs: sy.channel.Params) -> list[sy.channel.Payload]:
                found = {ch.key: ch for ch in channels} | {
                    ch.name: ch for ch in channels
                }
                try:
                    return [found[ref] for ref in sy.channel.lookups(refs)]
                except KeyError as e:
                    raise sy.NotFoundError(f"{refs} does not exist") from e

            def top_level(self, names: list[str]) -> list[sy.channel.Payload]:
                return [ch for ch in channels if ch.name in names]

        retriever: Any = Retriever()
        stream = Mock()
        client = Client(
            stream_client=stream,
            async_client=Mock(),
            unary_client=Mock(),
            file_transport=Mock(),
            retriever=retriever,
            deleter=Mock(),
            registry=Mock(),
        )
        return client, stream

    @pytest.mark.parametrize("table", [False, True])
    def test_one_shot_write_of_digits_that_are_only_a_name(self, table: bool) -> None:
        """Should write to the channel that a label below every key names, except 0,
        which is the key of a channel that was never created.
        """
        client, stream = self.one_shot_client(
            self.float_channel(65538, "2024"), self.float_channel(65540, "0")
        )
        unset: Any = {"0": [1.0]}
        with pytest.raises(sy.NotFoundError, match="0"):
            client.write(0, pd.DataFrame(unset) if table else unset)
        assert stream.mock_calls == []
        send = stream.with_codec.return_value.stream.return_value.send
        send.side_effect = ConnectionError("sent")
        named: Any = {"2024": [1.0]}
        with pytest.raises(ConnectionError, match="sent"):
            client.write(0, pd.DataFrame(named) if table else named)
        (request,) = send.call_args.args
        assert request.config.keys == [65538]

    @pytest.mark.parametrize("form", [dict, pd.DataFrame, sy.Frame])
    @pytest.mark.parametrize("keyed", [False, True])
    def test_one_shot_write_of_digits_that_name_another_channel(
        self, form: Callable[[Any], Any], keyed: bool
    ) -> None:
        """Should fail and open no stream when a label of digits is the name of a
        channel with another key, also when no channel has the key.
        """
        channels = [self.float_channel(65538, "1048580")]
        if keyed:
            channels.append(self.float_channel(1048580, "other"))
        client, stream = self.one_shot_client(*channels)
        with pytest.raises(
            sy.ValidationError, match="1048580 is the name of channel 65538"
        ):
            client.write(0, form({"1048580": [1.0]}))
        assert stream.mock_calls == []

    def test_adapt_single_string(self, client: sy.Synnax) -> None:
        """Should correctly adapt a single string into a string based series"""
        ch = client.channels.create(
            name=f"test_{random_name()}",
            virtual=True,
            data_type=sy.DataType.STRING,
        )
        adapter = WriteFrameAdapter(retriever=client.channels._retriever)
        adapter.update(ch.name)
        adapted = adapter.adapt({ch.name: "hello"})
        assert adapted[ch.key][0] == "hello"

    def test_adapt_single_string_name_value_pair(self, client: sy.Synnax) -> None:
        ch = client.channels.create(
            name=f"test_{random_name()}",
            virtual=True,
            data_type=sy.DataType.STRING,
        )
        adapter = WriteFrameAdapter(retriever=client.channels._retriever)
        adapter.update(ch.name)
        adapted = adapter.adapt(ch.name, "hello")
        assert adapted[ch.key][0] == "hello"

    def test_adapt_list_of_strings_to_single_channel(self, client: sy.Synnax) -> None:
        """Should adapt a list of strings for one channel into one string series"""
        ch = client.channels.create(
            name=f"test_{random_name()}",
            virtual=True,
            data_type=sy.DataType.STRING,
        )
        adapter = WriteFrameAdapter(retriever=client.channels._retriever)
        adapter.update(ch.name)
        adapted = adapter.adapt(ch.name, ["hello", "world"])
        assert adapted.channels == [ch.key]
        assert list(adapted[ch.key]) == ["hello", "world"]


@pytest.mark.framer
class TestReadFrameAdapter:
    """Comprehensive tests for ReadFrameAdapter functionality."""

    @pytest.fixture(scope="class")
    @classmethod
    def channels(cls, client: sy.Synnax) -> tuple[sy.Channel, sy.Channel, sy.Channel]:
        """Create three test channels for adapter testing."""
        ch1 = client.channels.create(
            name=f"test_read_adapter_ch1_{random_name()}",
            virtual=True,
            data_type=sy.DataType.FLOAT64,
        )
        ch2 = client.channels.create(
            name=f"test_read_adapter_ch2_{random_name()}",
            virtual=True,
            data_type=sy.DataType.INT64,
        )
        ch3 = client.channels.create(
            name=f"test_read_adapter_ch3_{random_name()}",
            virtual=True,
            data_type=sy.DataType.FLOAT32,
        )
        return ch1, ch2, ch3

    def test_initialization(self, client: sy.Synnax) -> None:
        """Should successfully initialize a ReadFrameAdapter."""
        adapter = ReadFrameAdapter(client.channels._retriever)
        assert adapter.retriever is not None
        assert adapter.keys == []
        assert adapter.codec is not None

    @pytest.mark.parametrize(
        ("keys", "streamed", "columns"),
        [
            pytest.param([4, 1], True, [4], id="streamed calculation"),
            pytest.param([1], True, [1], id="streamed index alone"),
            pytest.param([4, 3, 1], True, [1, 3, 4], id="streamed beside stored data"),
            pytest.param([4, 1], False, [1, 4], id="read"),
        ],
    )
    def test_adapt_index_beside_calculation(
        self, keys: list[int], streamed: bool, columns: list[int]
    ) -> None:
        """Should give a streamed frame of calculations no column of their clock, and
        keep their time."""
        channels = [
            ChannelPayload(
                key=1, name="t", data_type=sy.DataType.TIMESTAMP, is_index=True
            ),
            ChannelPayload(key=3, name="data", data_type=sy.DataType.FLOAT32, index=1),
            ChannelPayload(
                key=4,
                name="calc",
                data_type=sy.DataType.FLOAT32,
                virtual=True,
                calculated=True,
            ),
        ]
        series = {
            1: sy.Series([5], data_type=sy.DataType.TIMESTAMP, clock=1),
            3: sy.Series([2.0], data_type=sy.DataType.FLOAT32, clock=1),
            4: sy.Series([1.0], data_type=sy.DataType.FLOAT32, clock=1),
        }
        adapter = ReadFrameAdapter(Retriever(client=MockUnaryClient()))
        adapter.apply(ReadChannels(lookups=[1, 3, 4], found=channels, fetched=channels))
        fr = adapter.adapt(
            sy.Frame(keys, [series[key] for key in keys]), streamed=streamed
        )
        assert fr.channels == columns
        assert list(fr.time(keys[0])) == [5]

    def test_update_with_keys(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should update adapter with channel keys without creating name mapping."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.key, ch2.key])

        # Should store keys directly
        assert adapter.keys == [ch1.key, ch2.key]

    def test_update_with_names(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should update adapter with channel names and create key->name mapping."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.name, ch2.name])

        # Should store keys (not names)
        assert adapter.keys == [ch1.key, ch2.key]

    def test_update_with_nonexistent_channel(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when updating with a nonexistent channel name."""
        adapter = ReadFrameAdapter(client.channels._retriever)
        with pytest.raises(
            sy.NotFoundError,
            match="nonexistent_channel_name_12345 does not exist",
        ):
            adapter.update(["nonexistent_channel_name_12345"])

    def test_adapt_with_keys_no_conversion(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should return frame unchanged when adapter was updated with keys."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.key, ch2.key])

        # Create a frame with keys
        original_frame = sy.Frame(
            [ch1.key, ch2.key],
            [
                sy.Series([1.0, 2.0, 3.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20, 30], data_type=sy.DataType.INT64),
            ],
        )

        adapted_frame = adapter.adapt(original_frame)

        # Frame should be returned unchanged
        assert adapted_frame.channels == [ch1.key, ch2.key]
        assert len(adapted_frame.series) == 2
        assert np.array_equal(adapted_frame[ch1.key], np.array([1.0, 2.0, 3.0]))
        assert np.array_equal(adapted_frame[ch2.key], np.array([10, 20, 30]))

    def test_adapt_with_names_conversion(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should convert channel keys to names when adapter was updated with names."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.name, ch2.name])

        # Create a frame with keys (as would come from server)
        frame_with_keys = sy.Frame(
            [ch1.key, ch2.key],
            [
                sy.Series([1.0, 2.0, 3.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20, 30], data_type=sy.DataType.INT64),
            ],
        )

        adapted_frame = adapter.adapt(frame_with_keys)

        # Keys should be converted to names
        assert adapted_frame.channels == [ch1.name, ch2.name]
        assert len(adapted_frame.series) == 2
        assert np.array_equal(adapted_frame[ch1.name], np.array([1.0, 2.0, 3.0]))
        assert np.array_equal(adapted_frame[ch2.name], np.array([10, 20, 30]))

    def test_adapt_filters_extra_channels(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should filter out channels not in the adapter mapping."""
        ch1, ch2, ch3 = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        # Only register ch1 and ch2
        adapter.update([ch1.name, ch2.name])

        # Create frame with all three channels
        frame_with_extra = sy.Frame(
            [ch1.key, ch2.key, ch3.key],
            [
                sy.Series([1.0, 2.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20], data_type=sy.DataType.INT64),
                sy.Series([100.0, 200.0], data_type=sy.DataType.FLOAT32),
            ],
        )

        adapted_frame = adapter.adapt(frame_with_extra)

        # Only ch1 and ch2 should remain
        assert len(adapted_frame.channels) == 2
        assert len(adapted_frame.series) == 2
        assert ch1.name in adapted_frame.channels
        assert ch2.name in adapted_frame.channels
        assert ch3.name not in adapted_frame.channels
        # Data should be preserved for kept channels
        assert np.array_equal(adapted_frame[ch1.name], np.array([1.0, 2.0]))
        assert np.array_equal(adapted_frame[ch2.name], np.array([10, 20]))

    def test_adapt_with_empty_frame(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should handle empty frames gracefully."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.name, ch2.name])

        # Create empty frame
        empty_frame = sy.Frame([], [])

        adapted_frame = adapter.adapt(empty_frame)

        assert len(adapted_frame.channels) == 0
        assert len(adapted_frame.series) == 0

    def test_adapt_with_no_matching_channels(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should return empty frame when no channels match the adapter mapping."""
        ch1, ch2, ch3 = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        # Register ch1 and ch2
        adapter.update([ch1.name, ch2.name])

        # Create frame with only ch3 (not in adapter)
        frame_no_match = sy.Frame(
            [ch3.key],
            [sy.Series([1.0, 2.0, 3.0], data_type=sy.DataType.FLOAT32)],
        )

        adapted_frame = adapter.adapt(frame_no_match)

        # All channels should be filtered out
        assert len(adapted_frame.channels) == 0
        assert len(adapted_frame.series) == 0

    def test_adapt_with_partial_matches(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should keep only matching channels and filter non-matching ones."""
        ch1, ch2, ch3 = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.name, ch3.name])  # Register ch1 and ch3

        # Frame contains ch1, ch2, ch3 but adapter only has ch1 and ch3
        frame_partial = sy.Frame(
            [ch1.key, ch2.key, ch3.key],
            [
                sy.Series([1.0, 2.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20], data_type=sy.DataType.INT64),
                sy.Series([100.0, 200.0], data_type=sy.DataType.FLOAT32),
            ],
        )

        adapted_frame = adapter.adapt(frame_partial)

        # Should only have ch1 and ch3
        assert len(adapted_frame.channels) == 2
        assert ch1.name in adapted_frame.channels
        assert ch3.name in adapted_frame.channels
        assert ch2.name not in adapted_frame.channels
        # Verify data integrity
        assert np.array_equal(adapted_frame[ch1.name], np.array([1.0, 2.0]))
        assert np.array_equal(adapted_frame[ch3.name], np.array([100.0, 200.0]))

    def test_adapt_preserves_series_data_types(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should preserve series data types during adaptation."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.name, ch2.name])

        frame = sy.Frame(
            [ch1.key, ch2.key],
            [
                sy.Series([1.0, 2.0, 3.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20, 30], data_type=sy.DataType.INT64),
            ],
        )

        adapted_frame = adapter.adapt(frame)

        # Data types should be preserved
        assert adapted_frame[ch1.name].data_type == sy.DataType.FLOAT64
        assert adapted_frame[ch2.name].data_type == sy.DataType.INT64

    def test_adapt_by_the_lookup_given(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should key each channel by the lookup that names it, and a channel that two
        lookups name by the last.
        """
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch2.key, ch1.key, ch2.name])
        frame = sy.Frame(
            [ch1.key, ch2.key],
            [
                sy.Series([1.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10], data_type=sy.DataType.INT64),
            ],
        )
        assert adapter.adapt(frame).channels == [ch2.name, ch1.key]

    def test_adapt_with_mixed_keys_and_names(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should handle frames with mixed keys and names (though unusual)."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.name, ch2.name])

        # Frame with mix of key and name (ch1 as key, ch2 as name)
        # This tests the isinstance(k, ChannelKey) check in adapt method
        frame_mixed = sy.Frame(
            [ch1.key, ch2.name],
            [
                sy.Series([1.0, 2.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20], data_type=sy.DataType.INT64),
            ],
        )

        adapted_frame = adapter.adapt(frame_mixed)

        # Both should be converted to names
        assert ch1.name in adapted_frame.channels
        # ch2.name should remain unchanged since it's already a name
        assert ch2.name in adapted_frame.channels

    def test_adapt_preserves_series_order(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should preserve the order of series when adapting."""
        ch1, ch2, ch3 = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.name, ch2.name, ch3.name])

        frame = sy.Frame(
            [ch1.key, ch2.key, ch3.key],
            [
                sy.Series([1.0, 2.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20], data_type=sy.DataType.INT64),
                sy.Series([100.0, 200.0], data_type=sy.DataType.FLOAT32),
            ],
        )

        adapted_frame = adapter.adapt(frame)

        # Order should be preserved
        assert adapted_frame.channels[0] == ch1.name
        assert adapted_frame.channels[1] == ch2.name
        assert adapted_frame.channels[2] == ch3.name

    def test_codec_update(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should update codec with channel keys and data types."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)

        initial_codec = adapter.codec

        adapter.update([ch1.name, ch2.name])

        assert adapter.codec is initial_codec
        assert ch1.key in adapter.keys
        assert ch2.key in adapter.keys

    def test_multiple_updates(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should handle multiple update calls correctly."""
        ch1, ch2, ch3 = channels
        adapter = ReadFrameAdapter(client.channels._retriever)

        adapter.update([ch1.name, ch2.name])
        assert len(adapter.keys) == 2

        adapter.update([ch3.name])
        assert len(adapter.keys) == 1
        assert adapter.keys == [ch3.key]

        # Adapt should now only work for ch3
        frame = sy.Frame(
            [ch1.key, ch2.key, ch3.key],
            [
                sy.Series([1.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10], data_type=sy.DataType.INT64),
                sy.Series([100.0], data_type=sy.DataType.FLOAT32),
            ],
        )

        adapted_frame = adapter.adapt(frame)
        assert len(adapted_frame.channels) == 1
        assert adapted_frame.channels[0] == ch3.name

    def test_update_switches_between_keys_and_names(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should correctly switch between key mode and name mode."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)

        # Start with names
        adapter.update([ch1.name, ch2.name])
        frame_names = sy.Frame(
            [ch1.key, ch2.key],
            [
                sy.Series([1.0, 2.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10, 20], data_type=sy.DataType.INT64),
            ],
        )
        adapted_names = adapter.adapt(frame_names)
        assert adapted_names.channels == [ch1.name, ch2.name]

        # Switch to keys
        adapter.update([ch1.key, ch2.key])
        frame_keys = sy.Frame(
            [ch1.key, ch2.key],
            [
                sy.Series([3.0, 4.0], data_type=sy.DataType.FLOAT64),
                sy.Series([30, 40], data_type=sy.DataType.INT64),
            ],
        )
        adapted_keys = adapter.adapt(frame_keys)
        # Should return unchanged (keys)
        assert adapted_keys.channels == [ch1.key, ch2.key]

    def test_adapt_records_names_with_keys(
        self, client: sy.Synnax, channels: tuple[sy.Channel, sy.Channel, sy.Channel]
    ) -> None:
        """Should record the channel names in a key-keyed frame."""
        ch1, ch2, _ = channels
        adapter = ReadFrameAdapter(client.channels._retriever)
        adapter.update([ch1.key, ch2.key])
        frame = sy.Frame(
            [ch1.key, ch2.key],
            [
                sy.Series([1.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10], data_type=sy.DataType.INT64),
            ],
        )
        adapted = adapter.adapt(frame)
        assert adapted.channels == [ch1.key, ch2.key]
        assert list(adapted.to_df().columns) == [ch1.name, ch2.name]

    @pytest.mark.parametrize("by_name", [True, False])
    def test_adapt_sorts_into_requested_order(
        self,
        client: sy.Synnax,
        channels: tuple[sy.Channel, sy.Channel, sy.Channel],
        by_name: bool,
    ) -> None:
        """Should sort the series into the order of the requested channels."""
        ch1, ch2, ch3 = channels
        requested = [ch3, ch1, ch2]
        adapter = ReadFrameAdapter(client.channels._retriever)
        if by_name:
            adapter.update([ch.name for ch in requested])
        else:
            adapter.update([ch.key for ch in requested])
        frame = sy.Frame(
            [ch1.key, ch2.key, ch3.key],
            [
                sy.Series([1.0], data_type=sy.DataType.FLOAT64),
                sy.Series([10], data_type=sy.DataType.INT64),
                sy.Series([100.0], data_type=sy.DataType.FLOAT32),
            ],
        )
        adapted = adapter.adapt(frame)
        assert list(adapted.to_df().columns) == [ch.name for ch in requested]
        assert list(adapted.to_df()[ch3.name]) == [100.0]

    @pytest.mark.parametrize("by_name", [True, False])
    def test_adapt_keeps_first_position_of_repeated_channel(
        self,
        client: sy.Synnax,
        channels: tuple[sy.Channel, sy.Channel, sy.Channel],
        by_name: bool,
    ) -> None:
        """Should order a repeated channel by its first requested position."""
        ch1, ch2, _ = channels
        requested = [ch1, ch2, ch1]
        adapter = ReadFrameAdapter(client.channels._retriever)
        if by_name:
            adapter.update([ch.name for ch in requested])
        else:
            adapter.update([ch.key for ch in requested])
        frame = sy.Frame(
            [ch2.key, ch1.key],
            [
                sy.Series([10], data_type=sy.DataType.INT64),
                sy.Series([1.0], data_type=sy.DataType.FLOAT64),
            ],
        )
        adapted = adapter.adapt(frame)
        assert list(adapted.to_df().columns) == [ch1.name, ch2.name]


@pytest.mark.framer
class TestIsDataframe:
    def test_data_frame(self) -> None:
        """Should be true for a pandas DataFrame."""
        assert is_dataframe(pd.DataFrame({"a": [1]}))

    @pytest.mark.parametrize(
        "value", [{"a": [1]}, [1, 2], sy.Frame({1: sy.Series([1])}), None]
    )
    def test_other_values(self, value: object) -> None:
        """Should be false for any value that is not a DataFrame."""
        assert not is_dataframe(value)


@pytest.mark.framer
@pytest.mark.skipif(sys.version_info < (3, 15), reason="lazy imports need Python 3.15")
class TestFramePandasLoading:
    def test_frame_without_pandas(self) -> None:
        """Should build frames from mappings and lists without loading pandas."""
        script = (
            "import sys\n"
            "import synnax as sy\n"
            "f = sy.Frame({1: sy.Series([1.0, 2.0])})\n"
            "sy.Frame([1, 2], [sy.Series([1]), sy.Series([2])])\n"
            "sy.Frame(f)\n"
            "print('pandas' in sys.modules)\n"
        )
        result = subprocess.run(
            [sys.executable, "-c", script], capture_output=True, text=True, timeout=60
        )
        assert result.returncode == 0, result.stderr
        assert result.stdout.strip() == "False"


_A = ChannelPayload(
    key=1, name="a_time", data_type=sy.DataType.TIMESTAMP, is_index=True
)
_B = ChannelPayload(
    key=2, name="b_time", data_type=sy.DataType.TIMESTAMP, is_index=True
)
_D = ChannelPayload(key=3, name="d", data_type=sy.DataType.FLOAT64, index=1)


def _stamps(
    values: list[int], alignment: int, clock: int, stretch: int = 0
) -> sy.Series:
    return sy.Series(
        values,
        data_type=sy.DataType.TIMESTAMP,
        alignment=sy.Alignment(stretch, alignment),
        clock=clock,
    )


def _values(
    values: list[float], alignment: int, clock: int, stretch: int = 0
) -> sy.Series:
    return sy.Series(
        values,
        data_type=sy.DataType.FLOAT64,
        alignment=sy.Alignment(stretch, alignment),
        clock=clock,
    )


@pytest.mark.framer
class TestReadFrameAdapterClocks:
    def test_channel_on_two_clocks(self) -> None:
        """Should pair each series of a channel on two clocks with the time of its own
        clock, as a read across a change of index holds, and leave a blank where the
        channel has no sample."""
        fr = _read(
            [3],
            sy.Frame(
                [3, 3, 1, 2],
                [
                    _values([1.0], 0, 1),
                    _values([2.0], 1, 2),
                    _stamps([100], 0, 1),
                    _stamps([500, 600], 0, 2),
                ],
            ),
        )
        assert list(fr.time(3)) == [100, 600]
        d = fr.to_df()["d"]
        assert d.index.astype("int64").tolist() == [100, 500, 600]
        assert d.isna().tolist() == [False, True, False]
        assert d.dropna().tolist() == [1.0, 2.0]

    def test_channel_on_two_clocks_at_alignments_of_one(self) -> None:
        """Should pair each series with the time of its own clock when the time of the
        first clock also holds every alignment of the channel."""
        fr = _read(
            [3],
            sy.Frame(
                [3, 3, 1, 2],
                [
                    _values([1.0], 0, 1),
                    _values([2.0], 1, 2),
                    _stamps([100, 200], 0, 1),
                    _stamps([500, 600], 0, 2),
                ],
            ),
        )
        d = fr.to_df()["d"].dropna()
        assert d.index.astype("int64").tolist() == [100, 600]
        assert d.tolist() == [1.0, 2.0]

    def test_channel_on_two_clocks_with_one_untimed(self) -> None:
        """Should index the DataFrame by position when the frame holds the time of
        only one clock of a channel on two clocks."""
        fr = _read(
            [3],
            sy.Frame(
                [3, 3, 2],
                [_values([1.0], 0, 1), _values([2.0], 1, 2), _stamps([500, 600], 0, 2)],
            ),
        )
        df = fr.to_df()
        assert isinstance(df.index, pd.RangeIndex)
        assert df["d"].tolist() == [1.0, 2.0]


_SECOND = 10**9


_TIME_CASES = json.loads(
    (
        pathlib.Path(__file__).parents[3] / "core/testdata/frametimes/vectors.json"
    ).read_text(encoding="utf-8")
)["cases"]
"""The frames of joined reads that the TypeScript client shares."""


def _pass(first: int, count: int, *, clock: int = 1) -> tuple[sy.Series, sy.Series]:
    """Returns the values and the times of one frame of a contiguous read. Sample k has
    the value k, the stamp k seconds, and the exact number 100 + 2k. The first sample
    keeps its exact number, and each later one has the next."""
    k = np.arange(first, first + count)
    at = 100 + 2 * first
    values = sy.Series(k.astype(np.float64), alignment=at, clock=clock)
    times = sy.Series(
        k * _SECOND, data_type=sy.DataType.TIMESTAMP, alignment=at, clock=clock
    )
    scope_alignments([values, times])
    return values, times


@pytest.mark.framer
class TestScopedAlignments:
    """Frames that join contiguous reads, whose alignments name a sample only in the
    frame that brought them."""

    @staticmethod
    def _frame(
        *passes: tuple[sy.Series, sy.Series], timed: list[bool] | None = None
    ) -> sy.Frame:
        """Joins the passes in one frame, with the times of those that are timed."""
        fr = sy.Frame()
        for i, (values, times) in enumerate(passes):
            fr.append(4, values)
            if timed is None or timed[i]:
                fr._add_time(times)
        return fr

    def _expect_own_times(self, fr: sy.Frame, series: sy.Series) -> None:
        assert fr.time(series).to_numpy().astype(np.int64).tolist() == [
            int(v) * _SECOND for v in series.to_numpy()
        ]

    @pytest.mark.parametrize("second", [1, 5], ids=["overlapping", "in a row"])
    def test_joined_reads(self, second: int) -> None:
        """Should give each sample its own time, also in each cut."""
        one, two = _pass(0, 5), _pass(second, 5)
        for passes in ((one, two), (two, one)):
            fr = self._frame(*passes)
            for values, _ in passes:
                for start in range(5):
                    for stop in range(start + 1, 6):
                        self._expect_own_times(fr, values[start:stop])

    def test_dataframe_of_joined_reads(self) -> None:
        """Should index each sample by its own time."""
        df = self._frame(_pass(0, 5), _pass(5, 5)).to_df()
        assert (df.index.astype("int64") // _SECOND).tolist() == list(range(10))
        assert df[4].tolist() == list(range(10))

    def test_cut_with_the_bounds_of_another_read(self) -> None:
        """Should not take the times of a read that starts at the same number and has
        the same length."""
        one, two = _pass(0, 5), _pass(1, 3)
        cut = one[0][2:]
        assert (cut.alignment, len(cut)) == (two[1].alignment, len(two[1]))
        self._expect_own_times(self._frame(one, two), cut)

    def test_untimed_beside_a_timed_read(self) -> None:
        """Should not give the times of another read to samples read with no time."""
        one, two = _pass(0, 5), _pass(1, 3)
        fr = self._frame(one, two, timed=[False, True])
        for series in (one[0], one[0][2:]):
            with pytest.raises(sy.NotFoundError, match="holds no time for"):
                fr.time(series)
        self._expect_own_times(fr, two[0])

    def test_untimed_with_the_numbers_of_a_timed_read(self) -> None:
        """Should fail to_df when the times belong to another read."""
        one, two = _pass(0, 5), _pass(0, 5)
        fr = self._frame((one[0], two[1]))
        with pytest.raises(ValueError, match="alignments its time does not hold"):
            fr.to_df()

    @pytest.mark.parametrize(
        "case", _TIME_CASES, ids=[case["name"] for case in _TIME_CASES]
    )
    def test_shared_case(self, case: dict[str, Any]) -> None:
        """Should give the times of the cases that the TypeScript client shares."""
        fr = sy.Frame()
        read: list[sy.Series] = []
        for f in case["frames"]:
            position = {"alignment": f["alignment"], "clock": f["clock"]}
            values = sy.Series(np.array(f["values"] or [], np.float64), **position)
            times = sy.Series(
                np.array(f["times"] or [], np.int64),
                data_type=sy.DataType.TIMESTAMP,
                **position,
            )
            scope_alignments([values, times])
            read.append(values)
            if f["values"] is not None:
                fr.append(4, values)
            if f["times"] is not None:
                fr._add_time(times)
        for lookup in case["lookups"]:
            cut = read[lookup["frame"]][lookup["start"] : lookup["end"]]
            if lookup["times"] == "missing":
                with pytest.raises(sy.NotFoundError, match="holds no time for"):
                    fr.time(cut)
            elif lookup["times"] == "conflict":
                with pytest.raises(ValueError, match="two times for one sample"):
                    fr.time(cut)
            else:
                assert list(fr.time(cut)) == lookup["times"]

    def test_kept_by_copies(self) -> None:
        """Should keep the frame of the numbers in a copy, a conversion, and a pickled
        frame."""
        one, two = _pass(0, 5), _pass(1, 3)
        fr = pickle.loads(pickle.dumps(self._frame(one, two)))
        self._expect_own_times(fr, fr[4].series[0][2:])
        self._expect_own_times(self._frame(one, two), sy.Series(one[0])[2:])
        self._expect_own_times(
            self._frame(one, two), one[0].astype(sy.DataType.FLOAT32)[2:]
        )


_CALC = ChannelPayload(
    key=4,
    name="calc",
    data_type=sy.DataType.FLOAT64,
    virtual=True,
    calculated=True,
)


def _read(
    keys: list[int],
    frame: sy.Frame,
    *,
    read_clock: Callable[[int], None] | None = None,
    blocking: bool = True,
    reduction: sy.Reduction | None = None,
) -> sy.Frame:
    """Adapts frame as a read of keys over the fixed channels."""
    channels = [c for c in (_A, _B, _D, _CALC) if c.key in keys]
    client = MockUnaryClient(responses=[RetrieveResponse(channels=channels)])
    adapter = ReadFrameAdapter(
        Retriever(client=client),
        read_clock=read_clock,
        blocking=blocking,
        reduction=reduction,
    )
    adapter.update(keys)
    return adapter.adapt(frame)


def _writer(
    channels: list[Any],
    found: list[ChannelPayload],
    *,
    clocks: list[int] | None = None,
    groups: list[Any] | None = None,
    strict: bool = False,
) -> WriteFrameAdapter:
    """Returns the adapter of a writer open on channels. Any later lookup fails."""
    client = MockUnaryClient(responses=[RetrieveResponse(channels=found)])
    adapter = WriteFrameAdapter(
        retriever=Retriever(client=client), strict_data_types=strict
    )
    adapter.update(channels, time_groups=groups)
    adapter.set_clocks(clocks or [])
    return adapter


def _index(key: int, name: str) -> ChannelPayload:
    return ChannelPayload(
        key=key, name=name, data_type=sy.DataType.TIMESTAMP, is_index=True, index=key
    )


def _data(key: int, index: int, name: str = "") -> ChannelPayload:
    return ChannelPayload(
        key=key, name=name or f"d{key}", data_type=sy.DataType.FLOAT64, index=index
    )


def _columns(frame: sy.Frame) -> dict[int | str, list[Any]]:
    assert len(set(frame.channels)) == len(frame.channels)
    return {
        k: s.to_numpy().astype("int64").tolist()
        if s.data_type == sy.DataType.TIMESTAMP
        else s.to_numpy().tolist()
        for k, s in zip(frame.channels, frame.series, strict=True)
    }


def _mixed(data: dict[int | str, list[Any]]) -> sy.Frame:
    """Returns a frame that holds "time" beside channel keys."""
    frame = sy.Frame()
    for col, samples in data.items():
        frame.append(col, sy.Series(samples))
    return frame


def _data_of(data: dict[int | str, Any]) -> dict[int | str, Any]:
    """Returns data, typed as a write of names and keys."""
    return data


class TestWriteTime:
    """The reserved "time" key of a write. Needs no Core."""

    @pytest.mark.parametrize(
        ("data", "series"),
        [
            ({"time": [5, 6], 3: [1.0, 2.0]}, None),
            (["time", 3], [[5, 6], [1.0, 2.0]]),
            ((3, "time"), [[1.0, 2.0], [5, 6]]),
            (pd.DataFrame({"time": [5, 6], 3: [1.0, 2.0]}), None),
            (_mixed({"time": [5, 6], 3: [1.0, 2.0]}), None),
            (
                {
                    "time": [sy.Timestamp(5), sy.Timestamp(6)],
                    3: np.array([1.0, 2.0]),
                },
                None,
            ),
        ],
    )
    def test_every_form(self, data: Any, series: Any) -> None:
        """Should send the time under the clock of the channel, with no lookup of a
        channel named time, in a frame that the codec takes."""
        adapter = _writer([3], [_data(3, 1)], clocks=[1])
        frame = adapter.adapt(data, series)
        assert _columns(frame) == {3: [1.0, 2.0], 1: [5, 6]}
        time = frame.series[frame.channels.index(1)]
        assert time.data_type == sy.DataType.TIMESTAMP
        assert time.clock == 1
        adapter.codec.encode(frame)

    def test_one_time_for_each_clock(self) -> None:
        """Should send one time for channels that share a clock, and one for each
        other clock of the write."""
        adapter = _writer(
            [3, 4, 5, 6],
            [_data(3, 1), _data(4, 1), _data(5, 2), _data(6, 7)],
            clocks=[1, 2, 7],
        )
        frame = adapter.adapt(_data_of({"time": [5], 3: [1.0], 4: [2.0], 5: [3.0]}))
        assert _columns(frame) == {3: [1.0], 4: [2.0], 5: [3.0], 1: [5], 2: [5]}

    def test_index_of_the_writer(self) -> None:
        """Should send the time as the samples of an index that the writer holds."""
        adapter = _writer([1, 3], [_index(1, "stamps"), _data(3, 1)], clocks=[1])
        frame = adapter.adapt(_data_of({"time": [5], 3: [1.0]}))
        assert _columns(frame) == {3: [1.0], 1: [5]}

    @pytest.mark.parametrize("open_on", [[1, 3], [3]])
    def test_time_of_text(self, open_on: list[int]) -> None:
        """Should refuse a time of text, for an index in the writer and outside it."""
        found = [ch for ch in (_index(1, "stamps"), _data(3, 1)) if ch.key in open_on]
        adapter = _writer(open_on, found, clocks=[1])
        with pytest.raises(sy.ValidationError, match="cannot hold string samples"):
            adapter.adapt(_data_of({"time": sy.Series(["a"]), 3: [1.0]}))

    @pytest.mark.parametrize(("open_on", "clock"), [([1, 3], 0), ([3], 1)])
    def test_time_from_a_read(self, open_on: list[int], clock: int) -> None:
        """Should drop the clock that a time from a read names."""
        found = [ch for ch in (_index(1, "stamps"), _data(3, 1)) if ch.key in open_on]
        adapter = _writer(open_on, found, clocks=[1])
        read = sy.Series([sy.Timestamp(5)], clock=77)
        frame = adapter.adapt(_data_of({"time": read, 3: [1.0]}))
        assert frame.series[frame.channels.index(1)].clock == clock

    def test_index_given_by_name(self) -> None:
        """Should keep the time given for an index, and fill only the other clock."""
        adapter = _writer(
            ["stamps", 3, 4],
            [_index(2, "stamps"), _data(3, 1), _data(4, 2)],
            clocks=[1, 2],
        )
        frame = adapter.adapt(
            _data_of({"time": [5], 3: [1.0], "stamps": [9], 4: [2.0]})
        )
        assert _columns(frame) == {3: [1.0], 2: [9], 4: [2.0], 1: [5]}

    def test_several_series(self) -> None:
        """Should send each time series of a frame that holds many for a channel."""
        adapter = _writer([3], [_data(3, 1)], clocks=[1])
        written = _mixed({"time": [5], 3: [1.0]})
        written.append("time", sy.Series([6]))
        written.append(3, sy.Series([2.0]))
        frame = adapter.adapt(written)
        assert [list(s) for s in frame[1].series] == [[5], [6]]

    def test_channel_without_index(self) -> None:
        """Should send the time of a channel with no index under the clock that the
        Core returned for it."""
        adapter = _writer([3, 4], [_data(3, 1), _data(4, 0)], clocks=[1, 9])
        assert _columns(adapter.adapt(_data_of({"time": [5], 4: [1.0]}))) == {
            4: [1.0],
            9: [5],
        }

    @pytest.mark.parametrize(
        ("data", "want"),
        [
            ({"time": [5], 3: [1.0]}, {3: [1.0], 1: [5]}),
            ({"time": [5], 4: [1.0]}, {4: [1.0], 2: [5]}),
            (
                {"time": [5], 3: [1.0], 4: [2.0], 5: [3.0]},
                {3: [1.0], 4: [2.0], 5: [3.0], 1: [5], 2: [5]},
            ),
            ({"time": [5], 8: [1.0]}, {8: [1.0], 1: [5]}),
            ({"time": [5], 3: [1.0], 6: [9]}, {3: [1.0], 6: [9], 1: [5]}),
        ],
    )
    def test_groups(self, data: Any, want: dict[int, list[Any]]) -> None:
        """Should send the time once under each clock that the Core returned for the
        groups of the write. Groups 1 and 3 share an index, so they share a clock, and
        channel 8 is of group 1 but has another index."""
        adapter = _writer(
            [3, 4, 5, 8, 6],
            [_data(3, 1), _data(4, 2), _data(5, 1), _data(8, 7), _index(6, "stamps")],
            clocks=[1, 2, 1],
            groups=[[3, 8], [4], [5]],
        )
        assert _columns(adapter.adapt(data)) == want

    @pytest.mark.parametrize(
        ("data", "want"),
        [
            ({"time": [5], 4: [1.0]}, {4: [1.0], 2: [5]}),
            (
                {"time": [5], 3: [1.0], 8: [2.0], 4: [3.0]},
                {3: [1.0], 8: [2.0], 4: [3.0], 1: [5], 2: [5]},
            ),
            (
                {"time": [5], 3: [1.0], 8: [2.0], 9: [3.0]},
                {3: [1.0], 8: [2.0], 9: [3.0], 1: [5]},
            ),
        ],
    )
    def test_channel_in_no_group(self, data: Any, want: dict[int, list[Any]]) -> None:
        """Should send the time of a channel with an index channel and no group under
        that index, or under the clock of a group that the index also times."""
        adapter = _writer(
            [3, 8, 4, 9],
            [_data(3, 1), _data(8, 7), _data(4, 2), _data(9, 7)],
            clocks=[1],
            groups=[[3, 8]],
        )
        frame = adapter.adapt(data)
        assert _columns(frame) == want
        adapter.codec.encode(frame)

    def test_virtual_channel_in_a_group(self) -> None:
        """Should refuse a time for a virtual channel, also when a group holds it."""
        adapter = _writer([4, 3], [_CALC, _data(3, 1)], clocks=[1], groups=[[4, 3]])
        with pytest.raises(sy.ValidationError, match="use its key"):
            adapter.adapt(_data_of({"time": [5], 4: [1.0]}))

    @pytest.mark.parametrize(
        "index",
        [
            pd.DatetimeIndex([5000, 6000]),
            pd.DatetimeIndex([5000, 6000], name="stamps"),
            pd.DatetimeIndex([5000, 6000]).as_unit("us"),
            pd.DatetimeIndex([5000, 6000], tz="UTC"),
            pd.DatetimeIndex([5000, 6000], tz="UTC").tz_convert("America/Denver"),
        ],
    )
    @pytest.mark.parametrize("strict", [False, True])
    def test_datetime_index(self, index: pd.DatetimeIndex, strict: bool) -> None:
        """Should send the DatetimeIndex of a DataFrame as the time, in nanoseconds
        since the epoch in UTC."""
        adapter = _writer(["d3"], [_data(3, 1)], clocks=[1], strict=strict)
        frame = adapter.adapt(pd.DataFrame({"d3": [1.0, 2.0]}, index=index))
        assert _columns(frame) == {3: [1.0, 2.0], 1: [5000, 6000]}
        adapter.codec.encode(frame)

    @pytest.mark.parametrize("column", ["time", "stamps"])
    def test_datetime_index_beside_a_time_column(self, column: str) -> None:
        """Should send the time column or the index channel column of a DataFrame, not
        its DatetimeIndex."""
        adapter = _writer(
            ["stamps", "d3"], [_index(1, "stamps"), _data(3, 1)], clocks=[1]
        )
        df = pd.DataFrame(
            {column: [7, 8], "d3": [1.0, 2.0]}, index=pd.DatetimeIndex([5, 6])
        )
        assert _columns(adapter.adapt(df)) == {1: [7, 8], 3: [1.0, 2.0]}

    def test_datetime_index_of_no_clock(self) -> None:
        """Should ignore a DatetimeIndex, a blank in it too, that is the time of no
        channel in the DataFrame."""
        adapter = _writer(["calc"], [_CALC])
        df = pd.DataFrame({"calc": [1.0]}, index=pd.DatetimeIndex([pd.NaT]))
        assert _columns(adapter.adapt(df)) == {4: [1.0]}

    def test_datetime_index_with_blank(self) -> None:
        """Should refuse a DatetimeIndex that holds a blank."""
        adapter = _writer(["d3"], [_data(3, 1)], clocks=[1])
        df = pd.DataFrame({"d3": [1.0]}, index=pd.DatetimeIndex([pd.NaT]))
        with pytest.raises(ValueError, match="'index' has missing values"):
            adapter.adapt(df)

    @pytest.mark.parametrize(
        ("channels", "groups"), [(["time", 3], None), ([3], [["time", 3]])]
    )
    def test_open_names_time(
        self, channels: list[int | str], groups: list[list[int | str]] | None
    ) -> None:
        """Should refuse an open list or a time group that names "time", and look up
        nothing."""
        with pytest.raises(
            sy.ValidationError,
            match=r'^"time" is not a channel\. Writes take time under "time", and '
            r"frame\.time\(channel\) gives a channel's time\. To write to a channel "
            r'named "time", use its key\.$',
        ):
            WriteFrameAdapter(retriever=Retriever(client=MockUnaryClient())).update(
                channels, time_groups=groups
            )

    def test_open_on_the_key_of_a_channel_named_time(self) -> None:
        """Should write a channel named time by its key, and take "time" as the time."""
        adapter = _writer([4], [_data(4, 2, "time")], clocks=[2])
        frame = adapter.adapt(_data_of({"time": [5], 4: [1.0]}))
        assert _columns(frame) == {2: [5], 4: [1.0]}

    @pytest.mark.parametrize(
        "data",
        [
            {"time": [5]},
            {"time": [5], 1: [6], 3: [1.0]},
            {"time": [5], 4: [1.0]},
            pd.DataFrame({"time": [5]}),
        ],
    )
    def test_time_of_no_channel(self, data: Any) -> None:
        """Should refuse a time with no channel to time: alone, beside its index, and
        beside a virtual channel."""
        adapter = _writer([1, 3, 4], [_index(1, "stamps"), _data(3, 1), _CALC])
        with pytest.raises(sy.ValidationError, match="use its key"):
            adapter.adapt(data)

    def test_virtual_channel_with_index(self) -> None:
        """Should refuse a time beside a virtual channel, which has no clock, also when
        its record names an index channel."""
        virtual = _data(4, 1)
        virtual.virtual = True
        adapter = _writer([3, 4], [_data(3, 1), virtual], clocks=[1])
        with pytest.raises(sy.ValidationError, match="use its key"):
            adapter.adapt(_data_of({"time": [5], 4: [1.0]}))

    def test_time_alone(self) -> None:
        """Should refuse a write of the time as one channel."""
        adapter = _writer([3], [_data(3, 1)], clocks=[1])
        with pytest.raises(sy.ValidationError, match="use its key"):
            adapter.adapt("time", [5])

    def test_strict(self) -> None:
        """Should refuse a time of another data type when strict."""
        adapter = _writer([3], [_data(3, 1)], clocks=[1], strict=True)
        with pytest.raises(sy.ValidationError, match="for the time of a write"):
            adapter.adapt(_data_of({"time": np.array([5.0]), 3: [1.0]}))

    def test_extra_channel(self) -> None:
        """Should name a channel that the writer does not hold, not the time."""
        adapter = _writer([3], [_data(3, 1)], clocks=[1])
        with pytest.raises(sy.PathError, match=r"extra keys \{8\}"):
            adapter.adapt(_data_of({"time": [5], 8: [1.0]}))

    def test_cached(self) -> None:
        """Should need no lookup for the time of a write, and one for a channel named
        time in any other use."""
        adapter = _writer([3], [_data(3, 1)], clocks=[1])
        assert adapter.is_cached(_data_of({"time": [5], 3: [1.0]}), is_write=True)
        assert not adapter.is_cached({"time": 5})

    @pytest.mark.parametrize(
        ("data", "want"),
        [
            ({"time": [5], "a": [1.0]}, ["a"]),
            (["a", "time"], ["a"]),
            (pd.DataFrame({"time": [5], "a": [1.0]}), ["a"]),
            (_mixed({"time": [5], 3: [1.0]}), [3]),
            ("a", ["a"]),
            ([], []),
        ],
    )
    def test_channels_of_write(self, data: Any, want: list[Any]) -> None:
        """Should open a one-call write on its channels, without the time."""
        assert channels_of_write(data) == want

    @pytest.mark.parametrize("data", ["time", ["time"], {"time": [5]}])
    def test_channels_of_write_of_time_alone(self, data: Any) -> None:
        """Should refuse a one-call write that holds only the time."""
        with pytest.raises(sy.ValidationError, match="use its key"):
            channels_of_write(data)


class TestFrameTime:
    def test_time_of_a_channel(self) -> None:
        """Should give a channel the time series of its clock, which is not a
        channel of the frame."""
        fr = _read(
            [3], sy.Frame([3, 1], [_values([1.0, 2.0], 0, 1), _stamps([5, 6], 0, 1)])
        )
        assert fr.channels == [3]
        assert 1 not in fr
        assert list(fr.time(3)) == [5, 6]

    def test_time_of_a_series(self) -> None:
        """Should give a series the time series under its clock."""
        fr = _read([3], sy.Frame([3, 1], [_values([1.0], 0, 1), _stamps([5], 0, 1)]))
        time = fr.time(fr[3].series[0])
        assert list(time) == [5]
        assert time.alignment == sy.Alignment(0, 0)

    def test_time_of_a_series_across_two_time_series(self) -> None:
        """Should give a series that spans two time series of its clock the stamps of
        both, in order."""
        fr = _read(
            [3],
            sy.Frame(
                [3, 1, 1],
                [
                    _values([2.5, 3.5, 4.5, 5.5], 2, 1),
                    _stamps([1, 2, 3, 4], 0, 1),
                    _stamps([5, 6, 7, 8], 4, 1),
                ],
            ),
        )
        time = fr.time(fr[3].series[0])
        assert list(time) == [3, 4, 5, 6]
        assert time.alignment == sy.Alignment(0, 2)
        assert time.clock == 1

    def test_time_slices_to_its_data(self) -> None:
        """Should give a series only the stamps at its own alignments."""
        fr = _read(
            [3],
            sy.Frame([3, 1], [_values([2.0, 3.0], 1, 1), _stamps([5, 6, 7, 8], 0, 1)]),
        )
        assert list(fr.time(3)) == [6, 7]

    def test_time_per_data_series(self) -> None:
        """Should give one time series per data series, with the same lengths."""
        fr = _read(
            [3],
            sy.Frame(
                [3, 3, 1, 1],
                [
                    _values([1.0, 2.0], 0, 1),
                    _values([3.0], 10, 1),
                    _stamps([5, 6], 0, 1),
                    _stamps([9, 10], 10, 1),
                ],
            ),
        )
        assert [len(s) for s in fr.time(3).series] == [2, 1]
        assert list(fr.time(3)) == [5, 6, 9]

    def test_time_of_a_reduced_read(self) -> None:
        """Should step through the alignments of a reduced read by its multiple."""
        values = _values([1.0, 2.0], 4, 1)
        values.alignment_multiple = 2
        stamps = _stamps([10, 20, 30], 2, 1)
        stamps.alignment_multiple = 2
        fr = _read([3], sy.Frame([3, 1], [values, stamps]))
        assert list(fr.time(3)) == [20, 30]

    def test_time_beside_raw_time(self) -> None:
        """Should give a reduced series the time of its own multiple when the frame
        also holds the raw time of its clock, as a limited read of a text channel
        beside it sends."""
        values = _values([1.0, 2.0], 0, 1)
        values.alignment_multiple = 2
        stamps = _stamps([5, 7], 0, 1)
        stamps.alignment_multiple = 2
        raw = _stamps([5, 6, 7, 8], 0, 1)
        fr = _read([3], sy.Frame([3, 1, 1], [values, raw, stamps]))
        assert list(fr.time(3)) == [5, 7]

    def test_time_across_reduced_time_series_beside_raw_time(self) -> None:
        """Should give a reduced series that spans two reduced time series their stamps
        when the raw time of its clock starts at the same alignments."""
        values = _values([2.0, 3.0, 4.0], 2, 1)
        values.alignment_multiple = 2
        reduced = [_stamps([1, 3], 0, 1), _stamps([5, 7], 4, 1)]
        for stamps in reduced:
            stamps.alignment_multiple = 2
        raw = [_stamps([1, 2, 3, 4], 0, 1), _stamps([5, 6, 7, 8], 4, 1)]
        fr = _read([3], sy.Frame([3, 1, 1, 1, 1], [values, *raw, *reduced]))
        assert list(fr.time(3)) == [3, 5, 7]

    def test_no_time_in_an_empty_time_series(self) -> None:
        """Should fail for a series whose clock has only an empty time series."""
        values = _values([1.0], 0, 1)
        fr = _read([3], sy.Frame([3, 1], [values, _stamps([], 0, 1)]))
        with pytest.raises(
            sy.NotFoundError,
            match=r"^The frame holds no time for the series\. The read marked it "
            r"untimed, or its stamps are in another frame of the read\. To get them "
            r"in this frame, read it without the channel that holds its time$",
        ):
            fr.time(fr[3].series[0])

    def test_no_time_between_alignments(self) -> None:
        """Should fail for a series at the step of its clock's time but between its
        alignments, as a series reduced from another start is."""
        values = _values([1.0, 2.0], 0, 1)
        values.alignment_multiple = 2
        stamps = _stamps([5, 7], 0, 1)
        stamps.alignment_multiple = 2
        fr = _read([3], sy.Frame([3, 1], [values, stamps]))
        between = _values([9.0], 1, 1)
        between.alignment_multiple = 2
        with pytest.raises(
            sy.NotFoundError,
            match=r"^The frame holds no time for the series\. The read marked it "
            r"untimed, or its stamps are in another frame of the read\. To get them "
            r"in this frame, read it without the channel that holds its time$",
        ):
            fr.time(between)

    def test_copy_keeps_time(self) -> None:
        """Should keep the time of a frame that it copies."""
        fr = _read(
            [3], sy.Frame([3, 1], [_values([1.0, 2.0], 0, 1), _stamps([5, 6], 0, 1)])
        )
        assert list(sy.Frame(fr).time(3)) == [5, 6]

    def test_time_of_samples_that_went_ahead(self) -> None:
        """Should time samples that went ahead with the stamps of a later frame."""
        # The Core streams samples that go ahead of their clock with no stamps, and owes
        # the stamps to a later frame that can hold no series of a requested channel.
        fr = _read([3], sy.Frame([3], [_values([1.0, 2.0], 0, 1)]))
        fr.append(_read([3], sy.Frame([1], [_stamps([5, 6], 0, 1)])))
        assert list(fr.time(3)) == [5, 6]

    def test_time_of_a_requested_index_in_another_frame(self) -> None:
        """Should time samples whose stamps come as a requested index in a later
        frame."""
        # A read that names an index gives each of its stamps once, in the steps of the
        # index.
        fr = _read([3, 1], sy.Frame([3], [_values([1.0, 2.0], 0, 1)]))
        with pytest.raises(sy.NotFoundError, match="another frame of the read"):
            fr.time(3)
        fr.append(_read([3, 1], sy.Frame([1], [_stamps([5, 6], 0, 1)])))
        assert list(fr.time(3)) == [5, 6]
        assert list(fr[1]) == [5, 6]

    def test_time_of_a_clock_with_no_samples(self) -> None:
        """Should keep the stamps of a clock whose samples are not in the frame, since
        they can be in an earlier frame."""
        fr = _read([4], sy.Frame([2], [_stamps([5, 6], 0, 2)]))
        assert len(fr.series) == 0
        assert list(fr.time(_values([1.0, 2.0], 0, 2))) == [5, 6]

    def test_no_time(self) -> None:
        """Should fail for a channel whose time the frame does not hold."""
        fr = _read([3], sy.Frame([3], [_values([1.0], 0, 1)]))
        with pytest.raises(
            sy.NotFoundError,
            match=r"^The frame holds no time for d\. The read marked it untimed, or "
            r"its stamps are in another frame of the read\. To get them in this "
            r"frame, read it without the channel that holds its time$",
        ):
            fr.time(3)

    def test_no_access_to_time(self) -> None:
        """Should name a channel whose time the caller may not read and the channel that
        holds the time, and still give the values."""
        asked: list[int] = []

        def refuse(clock: int) -> None:
            asked.append(clock)
            raise sy.AccessDenied("no access")

        fr = _read([3], sy.Frame([3], [_values([1.0, 2.0], 0, 1)]), read_clock=refuse)
        assert "2.0" in str(fr)
        assert asked == []
        total = sy.Frame()
        total.append(fr)
        for copy in (
            lambda: fr,
            lambda: sy.Frame(fr),
            lambda: total,
            lambda: pickle.loads(pickle.dumps(total)),
        ):
            frame = copy()
            for get in (
                lambda f=frame: f.time(3),
                lambda f=frame: f.time(f.series[0]),
                frame.to_df,
            ):
                with pytest.raises(
                    sy.AccessDenied,
                    match=r"^No access to the time of d\. Its times are on channel 1\. "
                    r"Ask an administrator for access to that channel\. You can still "
                    r"read the values of d$",
                ):
                    get()
            assert list(frame["d"]) == [1.0, 2.0]
            assert "2.0" in str(frame)
        assert asked == [1]

    @pytest.mark.parametrize("keys", [[3, 4], [4, 3]])
    def test_no_access_to_time_beside_no_index(self, keys: list[int]) -> None:
        """Should refuse to_df in any order of a channel whose time the caller may not
        read and a channel with no index."""

        def refuse(clock: int) -> None:
            raise sy.AccessDenied("no access")

        series = {3: _values([1.0], 0, 1), 4: _values([5.0], 0, 0)}
        fr = _read(keys, sy.Frame(keys, [series[k] for k in keys]), read_clock=refuse)
        with pytest.raises(sy.AccessDenied, match="No access to the time of d"):
            fr.to_df()

    def test_select_by_value_with_no_access_to_time(self) -> None:
        """Should select samples by value, which asks the Core for no time."""
        asked: list[int] = []
        fr = _read(
            [3],
            sy.Frame([3], [_values([1.0, 2.0, 3.0], 0, 1)]),
            read_clock=asked.append,
        )
        assert list(fr[np.asarray(fr["d"]) > 1.5]["d"]) == [2.0, 3.0]
        assert asked == []

    def test_no_access_to_time_in_two_threads(self) -> None:
        """Should name the refusal in a thread that asks while another waits."""
        both_ask = Barrier(2, timeout=5)

        def refuse(clock: int) -> None:
            both_ask.wait()
            raise sy.AccessDenied("no access")

        fr = _read([3], sy.Frame([3], [_values([1.0], 0, 1)]), read_clock=refuse)
        with ThreadPoolExecutor(2) as pool:
            for asked in [pool.submit(fr.time, 3) for _ in range(2)]:
                with pytest.raises(sy.AccessDenied, match="No access to the time of d"):
                    asked.result()

    def test_no_access_to_time_on_an_event_loop(self) -> None:
        """Should not wait for the Core, ask it one time, and name the refusal after
        its answer."""
        asked: list[int] = []
        answer = Event()

        def refuse(clock: int) -> None:
            asked.append(clock)
            answer.wait(timeout=5)
            raise sy.AccessDenied("no access")

        fr = _read(
            [3],
            sy.Frame([3], [_values([1.0], 0, 1)]),
            read_clock=refuse,
            blocking=False,
        )
        for _ in range(2):
            with pytest.raises(sy.NotFoundError, match="another frame of the read"):
                fr.time(3)
        answer.set()

        def refused() -> bool | None:
            try:
                fr.time(3)
            except sy.AccessDenied:
                return True
            except sy.NotFoundError:
                return None
            return False

        assert sy.poll(refused, timeout=5, interval=0.01) is True
        assert asked == [1]

    @pytest.mark.parametrize(
        "error", [None, sy.NotFoundError("gone"), freighter.Unreachable()]
    )
    def test_no_time_for_another_reason(self, error: Exception | None) -> None:
        """Should not blame access when the Core does not refuse the clock, and ask
        for it one time."""
        asked: list[int] = []

        def answer(clock: int) -> None:
            asked.append(clock)
            if error is not None:
                raise error

        fr = _read([3], sy.Frame([3], [_values([1.0], 0, 1)]), read_clock=answer)
        for _ in range(2):
            with pytest.raises(sy.NotFoundError, match="another frame of the read"):
                fr.time(3)
            assert isinstance(fr.to_df().index, pd.RangeIndex)
        assert asked == [1]

    @pytest.mark.parametrize(
        ("keys", "frame"),
        [
            ([3], sy.Frame([3, 1], [_values([1.0], 0, 1), _stamps([5], 0, 1)])),
            ([3, 1], sy.Frame([3], [_values([1.0], 0, 1)])),
            ([4], sy.Frame([4], [_values([1.0], 0, 0)])),
        ],
        ids=["time arrived", "clock requested", "no clock"],
    )
    def test_asks_for_no_clock(self, keys: list[int], frame: sy.Frame) -> None:
        """Should not ask the Core for a time that the frame holds, for a clock that
        the read holds, or for a channel with no clock."""

        def fail(clock: int) -> None:
            pytest.fail(f"asked for clock {clock}")

        fr = _read(keys, frame, read_clock=fail)
        fr.to_df()

    def test_no_time_for_a_virtual_channel(self) -> None:
        """Should say that a virtual channel has no time."""
        fr = _read([4], sy.Frame([4], [_values([1.0], 0, 0)]))
        with pytest.raises(
            sy.NotFoundError,
            match=r"^The frame holds no time for calc, because its samples came with "
            r"none$",
        ):
            fr.time(4)

    def test_no_time_for_alignments(self) -> None:
        """Should fail for a series at alignments that no time series holds."""
        fr = _read([3], sy.Frame([3, 1], [_values([1.0], 7, 1), _stamps([5], 0, 1)]))
        with pytest.raises(sy.NotFoundError, match="no time for d"):
            fr.time(3)

    def test_requested_index(self) -> None:
        """Should hold a requested index once, as its channel and as the time of the
        channels on it."""
        fr = _read(
            [1, 3], sy.Frame([1, 3], [_stamps([5, 6], 0, 1), _values([1.0, 2.0], 0, 1)])
        )
        assert list(fr[1]) == [5, 6]
        assert list(fr.time(3)) == [5, 6]
        assert list(fr.time(1)) == [5, 6]

    def test_index_alone(self) -> None:
        """Should keep the samples of an index that the read requests alone."""
        fr = _read([1], sy.Frame([1], [_stamps([5, 6], 0, 1)]))
        assert list(fr[1]) == [5, 6]
        assert list(fr.time(1)) == [5, 6]

    def test_calculation_index(self) -> None:
        """Should hold a calculation's index as its channel and as time."""
        fr = _read([1, 4], sy.Frame([4, 1], [_values([2.0], 0, 1), _stamps([5], 0, 1)]))
        assert list(fr[1]) == [5]
        assert list(fr.time(4)) == [5]

    def test_time_with_no_series(self) -> None:
        """Should give "time" no samples when the frame holds no series for it, as for
        any channel."""
        fr = _read([3], sy.Frame([3, 1], [_values([1.0], 0, 1), _stamps([5], 0, 1)]))
        assert len(fr["time"]) == 0
        assert fr.get("time") is None

    def test_channel_named_time(self) -> None:
        """Should read a channel that takes the name time."""
        fr = sy.Frame({1: _stamps([5], 0, 1)})
        fr.names = {1: "time"}
        assert list(fr["time"]) == [5]

    def test_data_frame_index(self) -> None:
        """Should index a DataFrame by the time of its channels, named time."""
        fr = _read(
            [3], sy.Frame([3, 1], [_values([1.0, 2.0], 0, 1), _stamps([5, 6], 0, 1)])
        )
        df = fr.to_df()
        assert df.index.name == "time"
        assert list(df.index.astype("int64")) == [5, 6]
        assert list(df.columns) == ["d"]

    def test_data_frame_of_a_min_max_read(self) -> None:
        """Should index the least and the greatest samples by position, since they are
        not at the stamps of their group, also in an appended and a copied frame."""
        fr = _read(
            [3],
            sy.Frame([3, 1], [_values([1.0, 9.0], 0, 1), _stamps([5, 8], 0, 1)]),
            reduction=sy.LimitReduction(aggregation="min_max", point_limit=4),
        )
        total = sy.Frame()
        total.append(fr)
        for frame in (fr, sy.Frame(fr), total):
            df = frame.to_df()
            assert isinstance(df.index, pd.RangeIndex)
            assert df["d"].tolist() == [1.0, 9.0]
            assert list(frame.time(3)) == [5, 8]

    def test_data_frame_of_a_backfill(self) -> None:
        """Should stamp each sample in the data's order when a backfill with a higher
        stretch number comes before later data, on an index that holds a sample the
        channel skipped."""
        fr = _read(
            [3],
            sy.Frame(
                [3, 3, 1, 1],
                [
                    _values([1.0, 2.0], 0, 1, stretch=5),
                    _values([4.0], 1, 1, stretch=2),
                    _stamps([10, 20], 0, 1, stretch=5),
                    _stamps([30, 40], 0, 1, stretch=2),
                ],
            ),
        )
        assert list(fr.time(3)) == [10, 20, 40]
        d = fr.to_df()["d"].dropna()
        assert d.index.astype("int64").tolist() == [10, 20, 40]
        assert d.tolist() == [1.0, 2.0, 4.0]


@pytest.mark.framer
class TestWriteFrameAdapterRepeatedKeys:
    """Adapts frames without a Core."""

    def test_frame_with_two_series_for_one_channel(self) -> None:
        """It should keep every series of a channel that a frame holds twice."""
        ch = ChannelPayload(
            key=65537,
            name="repeated",
            data_type=sy.DataType.FLOAT64,
            virtual=True,
            leaseholder=1,
        )
        client = MockUnaryClient(responses=[RetrieveResponse(channels=[ch])])
        adapter = WriteFrameAdapter(retriever=Retriever(client=client))
        adapter.update(ch.key)
        o = adapter.adapt(
            sy.Frame([ch.key, ch.key], [sy.Series([1.0]), sy.Series([2.0])])
        )
        assert o.channels == [ch.key, ch.key]
        assert [list(s) for s in o.series] == [[1.0], [2.0]]
