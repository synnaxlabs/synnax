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
from collections.abc import Callable, Sequence
from types import MappingProxyType
from typing import Any
from uuid import UUID, uuid4

import numpy as np
import pandas as pd
import pytest

import synnax as sy
from synnax.framer.adapter import scope_alignments
from synnax.framer.frame import FramePayload, is_dataframe
from synnax.telem import CrudeSeries

pytestmark = pytest.mark.framer


def _values(
    values: CrudeSeries,
    at: int = 0,
    clock: int = 1,
    *,
    stretch: int = 0,
    step: int = 1,
    data_type: sy.DataType | None = None,
) -> sy.Series:
    """Returns samples on a clock from an alignment on."""
    return sy.Series(
        values,
        data_type=data_type,
        alignment=sy.Alignment(stretch, at),
        alignment_multiple=step,
        clock=clock,
    )


def _channel(
    key: int, name: str, *, group: UUID | None = None, path: str | None = None
) -> sy.Channel:
    """Returns a channel as a retrieve gives it."""
    return sy.Channel(
        key=key, name=name, data_type=sy.DataType.INT64, group=group, path=path
    )


def _stamps(
    values: list[int], at: int = 0, clock: int = 1, *, stretch: int = 0, step: int = 1
) -> sy.Series:
    """Returns the time of a clock from an alignment on."""
    return _values(
        values, at, clock, stretch=stretch, step=step, data_type=sy.DataType.TIMESTAMP
    )


def _read(values: Sequence[sy.Series], times: Sequence[sy.Series]) -> sy.Frame:
    """Returns a frame of channel 3, named d, that carries the time of its clocks as a
    read does.
    """
    frame = sy.Frame([3] * len(values), values)
    frame.names = {3: "d"}
    for time in times:
        frame._add_time(time)
    return frame


def _by_hand(values: Sequence[sy.Series], times: Sequence[sy.Series]) -> sy.Frame:
    """Returns the frame of _read with each time as a channel at the key of its
    clock.
    """
    frame = sy.Frame([3] * len(values) + [t.clock for t in times], [*values, *times])
    frame.names = {3: "d"}
    return frame


def _index(df: pd.DataFrame) -> list[int]:
    return df.index.astype("int64").tolist()


def _cells(df: pd.DataFrame) -> dict[int | str, list[Any]]:
    """Returns the cells of each column, with None for a blank."""
    return {
        col: [None if pd.isna(cell) else cell for cell in df[col]] for col in df.columns
    }


class TestFrame:
    @pytest.mark.parametrize(
        ("data", "series"),
        [
            ([1, 2], [np.array([1, 2, 3]), np.array([4, 5, 6])]),
            ((1, 2), (sy.Series([1, 2, 3]), sy.Series([4, 5, 6]))),
            ({1: sy.Series([1, 2, 3]), 2: sy.Series([4, 5, 6])}, None),
            (MappingProxyType({1: [1, 2, 3], 2: [4, 5, 6]}), None),
            (pd.DataFrame({1: [1, 2, 3], 2: [4, 5, 6]}), None),
            (FramePayload([1, 2], [sy.Series([1, 2, 3]), sy.Series([4, 5, 6])]), None),
        ],
        ids=["lists", "tuples", "dict", "mapping", "data frame", "payload"],
    )
    def test_construction(self, data: Any, series: Any) -> None:
        """Should keep each channel with its samples, in order."""
        frame = sy.Frame(data, series)
        assert frame.channels == [1, 2]
        assert [list(s) for s in frame.series] == [[1, 2, 3], [4, 5, 6]]

    def test_construction_from_frame(self) -> None:
        """Should share the series of a frame that it copies."""
        frame = sy.Frame({"big": sy.Series([1, 2, 3, 4])})
        copy = sy.Frame(frame)
        assert copy is not frame
        assert copy.series[0] is frame.series[0]

    @pytest.mark.parametrize(
        "values",
        [
            [1.0, np.nan],
            [pd.Timestamp("2026-01-01"), pd.NaT],
            [pd.Timestamp("2026-01-01", tz="UTC"), pd.NaT],
        ],
    )
    def test_refuse_data_frame_with_blank_cell(self, values: Any) -> None:
        """Should refuse a blank when a Frame is built from a DataFrame, so a write of
        the Frame cannot store it, and name the column."""
        with pytest.raises(ValueError, match="'pressure' has missing values"):
            sy.Frame(pd.DataFrame({"pressure": values}))

    def test_lookup(self) -> None:
        """Should find a column by the key or the name of its channel, whichever of them
        keys it, and nothing for a channel that is not in the frame."""
        frame = sy.Frame([1, "dog"], [sy.Series([1, 2]), sy.Series([3, 4])])
        frame.names = {1: "big", 2: "dog"}
        for label, want in ((1, [1, 2]), ("big", [1, 2]), (2, [3, 4]), ("dog", [3, 4])):
            assert label in frame
            assert list(frame[label]) == want
            got = frame.get(label)
            assert got is not None
            assert list(got) == want
        default = sy.MultiSeries([sy.Series([5])])
        for label in (3, "cat"):
            assert label not in frame
            assert len(frame[label]) == 0
            assert frame.get(label) is None
            assert frame.get(label, default) is default

    def test_lookup_of_a_shared_name(self) -> None:
        """Should refuse a name that two channels share, and not match a column of that
        name by a key."""
        frame = sy.Frame([1, 2], [sy.Series([1, 2]), sy.Series([3, 4])])
        frame.names = {1: "big", 2: "big"}
        with pytest.raises(sy.MultipleFoundError):
            frame["big"]
        assert list(frame[2]) == [3, 4]
        frame.channels = [1, "big"]
        assert list(frame[1]) == [1, 2]

    def test_channel_object(self) -> None:
        """Should find a column by a channel object: by its key, by the text that a read
        gave it, or by its path in a frame built from names."""
        in_folder = _channel(1, "data", group=uuid4())
        placed = _channel(1, "data", group=in_folder.group, path="folder.data")
        at_top = _channel(2, "other")
        accented = _channel(1, "data", group=in_folder.group, path="Caf\u00e9.data")
        one, two = sy.Series([1, 2]), sy.Series([3, 4])
        by_read = sy.Frame(["any text", "other"], [one, two])
        by_read._paths = {1: "any text", 2: "other"}
        for frame, ch, want in (
            (sy.Frame([1, 2], [one, two]), in_folder, [1, 2]),
            (by_read, in_folder, [1, 2]),
            (by_read, at_top, [3, 4]),
            (sy.Frame(["folder.data", "data"], [one, two]), placed, [1, 2]),
            (sy.Frame(["folder.data", "other"], [one, two]), at_top, [3, 4]),
            (sy.Frame(["Cafe\u0301.data", "data"], [one, two]), accented, [1, 2]),
            (sy.Frame([1, "other"], [one, two]), in_folder, [1, 2]),
        ):
            assert ch in frame
            assert list(frame[ch]) == want
            got = frame.get(ch)
            assert got is not None
            assert list(got) == want
        missing = _channel(3, "missing", group=uuid4())
        assert missing not in by_read
        assert by_read.get(missing) is None
        assert len(by_read[missing]) == 0

    @pytest.mark.parametrize(
        ("ch", "match"),
        [
            (sy.Channel(name="data", data_type=sy.DataType.INT64), "has no key"),
            (
                sy.Channel(
                    key=1, name="data", data_type=sy.DataType.INT64, group=uuid4()
                ),
                "Retrieve the channel with include_path",
            ),
        ],
    )
    def test_refuse_channel_object(self, ch: sy.Channel, match: str) -> None:
        """Should refuse a channel with no key, and one in a folder with no path in a
        frame built from names, which can hold another channel of its name."""
        frame = sy.Frame(["data"], [sy.Series([1, 2])])
        lookups: list[Callable[[], object]] = [
            lambda: frame[ch],
            lambda: frame.get(ch),
            lambda: frame.time(ch),
            lambda: ch in frame,
        ]
        for lookup in lookups:
            with pytest.raises(sy.ValidationError, match=match):
                lookup()


class TestToDF:
    @pytest.mark.parametrize(
        ("columns", "names", "want"),
        [
            pytest.param(
                [("big", [1, 2]), ("dog", ["x", "y"])],
                {},
                {"big": [1, 2], "dog": ["x", "y"]},
                id="names",
            ),
            pytest.param(
                [(1, [1, 2]), (2, [3, 4])],
                {1: "big", 2: "dog"},
                {"big": [1, 2], "dog": [3, 4]},
                id="known names of keys",
            ),
            pytest.param(
                [(1, [1]), (2, [2])], {2: "dog"}, {1: [1], "dog": [2]}, id="no name"
            ),
            pytest.param(
                [(1, [1]), (2, [2]), (3, [3])],
                {1: "big", 2: "big", 3: "dog"},
                {1: [1], 2: [2], "dog": [3]},
                id="shared name",
            ),
            pytest.param(
                [(30, [1, 2]), (10, [3]), (20, [5, 6]), (10, [4])],
                {},
                {30: [1, 2], 10: [3, 4], 20: [5, 6]},
                id="order of appearance",
            ),
            pytest.param([], {}, {}, id="empty frame"),
        ],
    )
    def test_columns(
        self,
        columns: list[tuple[int | str, list[Any]]],
        names: dict[int, str],
        want: dict[int | str, list[Any]],
    ) -> None:
        """Should give one column per channel, under its name, or its key when the name
        is not known or is shared."""
        frame = sy.Frame([c for c, _ in columns], [sy.Series(v) for _, v in columns])
        frame.names = names
        df = frame.to_df()
        assert list(df.columns) == list(want)
        assert _cells(df) == want

    def test_append_merges_names(self) -> None:
        """Should keep the channel names of an appended frame."""
        frame = sy.Frame()
        other = sy.Frame({1: sy.Series([1, 2])})
        other.names = {1: "big"}
        frame.append(other)
        assert _cells(frame.to_df()) == {"big": [1, 2]}

    @pytest.mark.parametrize(
        ("channels", "series", "names", "index", "want"),
        [
            pytest.param(
                [1, 2],
                [_stamps([10, 20]), _values([1.5, 2.5])],
                {1: "stamps", 2: "pressure"},
                [10, 20],
                {"pressure": [1.5, 2.5]},
                id="one time",
            ),
            pytest.param(
                ["stamps", "pressure"],
                [_stamps([10, 20]), _values([1.5, 2.5])],
                {1: "stamps", 2: "pressure"},
                [10, 20],
                {"pressure": [1.5, 2.5]},
                id="keyed by name",
            ),
            pytest.param(
                [1, 2],
                [_stamps([10, 20], clock=0), _values([1.5, 2.5])],
                {},
                [10, 20],
                {2: [1.5, 2.5]},
                id="time that names no clock",
            ),
            pytest.param(
                [1], [_stamps([10, 20])], {1: "stamps"}, [10, 20], {}, id="time alone"
            ),
            pytest.param(
                [1, 2, 3, 4, 5, 6],
                [
                    _stamps([10, 30]),
                    _values([1.5, 3.5]),
                    _values(["on", "off"]),
                    _stamps([20, 30], clock=4),
                    _values([2.0, 3.0], clock=4, data_type=sy.DataType.FLOAT32),
                    _values([{"k": 1}, {"k": 2}], clock=4),
                ],
                {1: "time", 2: "a", 4: "b_time", 5: "b"},
                [10, 20, 30],
                {
                    "a": [1.5, None, 3.5],
                    3: ["on", None, "off"],
                    "b": [None, 2.0, 3.0],
                    6: [None, {"k": 1}, {"k": 2}],
                },
                id="two times",
            ),
            pytest.param(
                [1, 2],
                [_stamps([]), _values([], data_type=sy.DataType.STRING)],
                {},
                [],
                {2: []},
                id="no samples",
            ),
        ],
    )
    def test_time_index(
        self,
        channels: list[int | str],
        series: list[sy.Series],
        names: dict[int, str],
        index: list[int],
        want: dict[int | str, list[Any]],
    ) -> None:
        """Should join the channels in one sorted UTC index named time, with a blank
        where a channel has no sample, and no column for a time."""
        frame = sy.Frame(channels, series)
        frame.names = names
        df = frame.to_df()
        assert df.index.equals(pd.to_datetime(index, unit="ns", utc=True))
        assert df.index.name == "time"
        assert list(df.columns) == list(want)
        assert _cells(df) == want

    @pytest.mark.parametrize(
        ("frame", "want"),
        [
            pytest.param(
                sy.Frame([2, 3], [_values([1, 2]), _values([3, 4])]),
                {2: [1, 2], 3: [3, 4]},
                id="time not held",
            ),
            pytest.param(
                sy.Frame(
                    [1, 2, 3],
                    [_stamps([10, 20]), _values([1.5]), _values([2.5], clock=0)],
                ),
                {1: [10, 20], 2: [1.5, None], 3: [2.5, None]},
                id="one channel with no clock",
            ),
            pytest.param(
                _read([_values([1.0]), _values([2.0], 1, 2)], [_stamps([5, 6], 0, 2)]),
                {"d": [1.0, 2.0]},
                id="one of two clocks not held",
            ),
            pytest.param(
                sy.Frame([2], [_values([], data_type=sy.DataType.STRING)]),
                {2: []},
                id="text with no samples",
            ),
            # A limit reduces the time that a read names, and keeps every text.
            pytest.param(
                sy.Frame([1, 2], [_stamps([10, 30], step=2), _values(["a", "b", "c"])]),
                {1: [10, 30, None], 2: ["a", "b", "c"]},
                id="reduced time beside a text",
            ),
            pytest.param(
                sy.Frame(
                    [1, 2, 3],
                    [
                        _stamps([10, 30], step=2),
                        _values([1.0, 3.0], step=2),
                        _values(["a", "b", "c"]),
                    ],
                ),
                {1: [10, 30, None], 2: [1.0, 3.0, None], 3: ["a", "b", "c"]},
                id="reduced time and samples beside a text",
            ),
        ],
    )
    def test_range_index(
        self, frame: sy.Frame, want: dict[int | str, list[Any]]
    ) -> None:
        """Should index the whole frame by position when it does not hold the time of
        every sample."""
        df = frame.to_df()
        assert isinstance(df.index, pd.RangeIndex)
        assert _cells(df) == want

    @pytest.mark.parametrize(
        "values", [[1, None, 2.5], ["a", None, "b"], [{"a": 1}, None, [2]]]
    )
    @pytest.mark.parametrize("timed", [False, True])
    def test_json_column_keeps_samples(self, values: list[Any], timed: bool) -> None:
        """Should keep each JSON sample as is in an object column, with None as null, so
        the column writes back."""
        times = [_stamps([1, 2, 3])] if timed else []
        data = _values(values, data_type=sy.DataType.JSON)
        column = _by_hand([data], times).to_df()["d"]
        assert column.dtype == object
        assert column.tolist() == values
        assert list(sy.Series(column, data_type=sy.DataType.JSON)) == values

    @pytest.mark.parametrize("values", [[1, None, 2.5], ["a", None, "b"]])
    def test_frame_of_json_scalars_and_nulls_refused(self, values: list[Any]) -> None:
        """Should refuse a Frame of a to_df JSON column of scalars and nulls, since with
        no channel a null among scalars is a missing value."""
        frame = sy.Frame({"dog": sy.Series(values, data_type=sy.DataType.JSON)})
        with pytest.raises(ValueError, match="'dog' has missing values"):
            sy.Frame(frame.to_df())

    def test_widen_across_types(self) -> None:
        """Should widen a channel that holds two data types into one column, and keep
        its series."""
        types = [sy.DataType.INT16, sy.DataType.FLOAT32]
        values = [
            _values([1, 2], data_type=types[0]),
            _values([2.5], 2, data_type=types[1]),
        ]
        frame = _by_hand(values, [_stamps([1, 2, 3])])
        column = frame.to_df()["d"]
        assert column.dtype == np.float32
        assert column.tolist() == [1, 2, 2.5]
        assert [s.data_type for s in frame[3].series] == types

    def test_text_against_numbers(self) -> None:
        """Should fail when a channel holds text and numbers."""
        with pytest.raises(
            TypeError, match=r"^cannot widen string and float64 into one data type$"
        ):
            sy.Frame([2, 2], [sy.Series(["a"]), sy.Series([1.5])]).to_df()

    def test_integers_with_blanks(self) -> None:
        """Should keep integers above 2^53 exact in a column with blanks."""
        big = 2**60 + 1
        frame = sy.Frame(
            [1, 2, 3, 4],
            [
                _stamps([10, 20]),
                _values([big, 2], data_type=sy.DataType.INT64),
                _stamps([15], clock=3),
                _values([7], clock=3, data_type=sy.DataType.UINT32),
            ],
        )
        df = frame.to_df()
        assert _cells(df) == {2: [big, None, 2], 4: [None, 7, None]}
        assert df[2].dtype == pd.Int64Dtype()
        assert df[4].dtype == pd.UInt32Dtype()

    def test_mask(self) -> None:
        """Should select rows with a mask that has one value for each row of to_df."""
        values = _values([1, 2, 3, 4])
        for frame in (
            sy.Frame({"d": values}),
            _read([values], [_stamps([5, 6, 7, 8])]),
        ):
            assert list(frame[frame["d"] > 1]["d"]) == [2, 3, 4]
        joined = sy.Frame(
            [1, 2, 3, 4],
            [
                _stamps([10, 30]),
                _values([1.5, 3.5]),
                _stamps([20, 30], clock=3),
                _values([2.0, 3.0], clock=3),
            ],
        )
        assert list(joined[joined.to_df()[4].to_numpy() > 2.5][2]) == [3.5]
        with pytest.raises(ValueError, match="wrong length"):
            joined[joined[2] > 2]


# A stamp that a frame holds twice comes from a stream, which can send one again.
_TIMED: dict[str, tuple[list[sy.Series], list[sy.Series], list[list[int]]]] = {
    "same alignments": ([_values([1.0, 2.0])], [_stamps([5, 6])], [[5, 6]]),
    "fewer samples than the time": (
        [_values([7.5, 8.5], 12, stretch=2)],
        [_stamps([1, 2, 3, 4, 5], 10, stretch=2)],
        [[3, 4]],
    ),
    "a gap": (
        [_values([1.0, 2.0]), _values([3.0], 10)],
        [_stamps([5, 6]), _stamps([9, 10], 10)],
        [[5, 6], [9]],
    ),
    "across two time series": (
        [_values([2.5, 3.5, 4.5, 5.5], 2)],
        [_stamps([1, 2, 3, 4]), _stamps([5, 6, 7, 8], 4)],
        [[3, 4, 5, 6]],
    ),
    "past a later time series that ends first": (
        [_values([4.5], 3)],
        [_stamps([10, 20, 30, 40]), _stamps([20], 1)],
        [[40]],
    ),
    "time series in descending order": (
        [_values([1.5])],
        [_stamps([30], 4), _stamps([20], 2), _stamps([10])],
        [[10]],
    ),
    "a backfill with a higher stretch number": (
        [_values([1.5, 2.5], stretch=5), _values([4.5], 1, stretch=2)],
        [_stamps([10, 20], stretch=5), _stamps([30, 40], stretch=2)],
        [[10, 20], [40]],
    ),
    "two clocks": (
        [_values([1.0]), _values([2.0], 1, 2)],
        [_stamps([100]), _stamps([500, 600], 0, 2)],
        [[100], [600]],
    ),
    "two clocks, with every alignment on the first": (
        [_values([1.0]), _values([2.0], 1, 2)],
        [_stamps([100, 200]), _stamps([500, 600], 0, 2)],
        [[100], [600]],
    ),
    "reduced": (
        [_values([1.0, 2.0], 8, step=2)],
        [_stamps([10, 20, 30, 40, 50], 2, step=2)],
        [[40, 50]],
    ),
    # A limited read of a text channel beside a reduced one sends the raw time too.
    "reduced beside the raw time": (
        [_values([1.0, 2.0], step=2)],
        [_stamps([5, 6, 7, 8]), _stamps([5, 7], step=2)],
        [[5, 7]],
    ),
    "reduced across two time series beside the raw time": (
        [_values([2.0, 3.0, 4.0], 2, step=2)],
        [
            _stamps([1, 2, 3, 4]),
            _stamps([5, 6, 7, 8], 4),
            _stamps([1, 3], step=2),
            _stamps([5, 7], 4, step=2),
        ],
        [[3, 5, 7]],
    ),
    "a stamp twice": (
        [_values([1.0, 2.0, 3.0])],
        [_stamps([5, 6]), _stamps([6, 7], 1)],
        [[5, 6, 7]],
    ),
    "a stamp twice, the older one last": (
        [_values([1.0, 2.0, 3.0])],
        [_stamps([7], 2), _stamps([5, 6, 7]), _stamps([5])],
        [[5, 6, 7]],
    ),
}


class TestTime:
    @staticmethod
    def expect(frame: sy.Frame, want: list[list[int]]) -> None:
        """Expects the time of each sample, by channel and by series."""
        assert [list(s) for s in frame.time(3).series] == want
        assert [list(s) for s in frame.time(_channel(3, "d")).series] == want
        for series, stamps in zip(frame[3].series, want, strict=True):
            time = frame.time(series)
            assert list(time) == stamps
            assert (time.alignment, time.clock) == (series.alignment, series.clock)

    @staticmethod
    def expect_data_frame(
        frame: sy.Frame, times: Sequence[sy.Series], want: list[list[int]]
    ) -> None:
        """Expects the samples of channel 3 at want, in an index of all times."""
        df = frame.to_df()
        assert (df.index.name, list(df.columns)) == ("time", ["d"])
        assert _index(df) == sorted({int(t) for s in times for t in s.to_numpy()})
        d = df["d"].dropna()
        assert dict(zip(_index(d.to_frame()), d, strict=True)) == dict(
            zip(
                [t for stamps in want for t in stamps],
                [v for s in frame[3].series for v in s],
                strict=True,
            )
        )

    @pytest.mark.parametrize(
        ("values", "times", "want"), _TIMED.values(), ids=_TIMED.keys()
    )
    def test_time_of_each_sample(
        self, values: list[sy.Series], times: list[sy.Series], want: list[list[int]]
    ) -> None:
        """Should give each sample the stamp at its alignment, on its clock and at its
        step, in a read, in a copy of it, and in a frame with the time as a channel."""
        frame = _read(values, times)
        for read in (frame, sy.Frame(frame)):
            self.expect(read, want)
            self.expect_data_frame(read, times, want)
        self.expect_data_frame(_by_hand(values, times), times, want)

    @pytest.mark.parametrize(
        ("frames", "want"),
        [
            pytest.param(
                [([_values([1.0, 2.0])], []), ([], [_stamps([5, 6])])],
                [[5, 6]],
                id="samples ahead of their stamps",
            ),
            pytest.param(
                [
                    ([_values([1.0, 2.0])], [_stamps([5, 6])]),
                    ([_values([3.0], 2)], [_stamps([5, 6, 7])]),
                ],
                [[5, 6], [7]],
                id="stamps again",
            ),
            pytest.param(
                [
                    ([_values([2.0, 3.0], 1)], [_stamps([6, 7], 1)]),
                    ([_values([1.0])], [_stamps([5, 6])]),
                ],
                [[6, 7], [5]],
                id="the older stamps last",
            ),
        ],
    )
    def test_time_across_appended_frames(
        self,
        frames: list[tuple[list[sy.Series], list[sy.Series]]],
        want: list[list[int]],
    ) -> None:
        """Should time each sample with the stamps of every frame of a stream."""
        total = sy.Frame()
        for values, times in frames:
            total.append(_read(values, times))
        self.expect(total, want)
        self.expect_data_frame(total, [t for _, times in frames for t in times], want)

    @pytest.mark.parametrize(
        ("values", "stamps", "want"),
        [
            pytest.param(
                [_values([3.5, 4.5])],
                [30, 40],
                [1.5, 2.5, 3.5, 4.5],
                id="same channels",
            ),
            pytest.param([], [30, 40], [1.5, 2.5, None, None], id="only the time"),
            pytest.param([], [30], [1.5, 2.5, None], id="only a shorter time"),
        ],
    )
    def test_appended_frames_built_by_hand(
        self, values: list[sy.Series], stamps: list[int], want: list[float | None]
    ) -> None:
        """Should stamp each sample by its position when frames built by hand, with
        every series at alignment 0, are appended."""
        frame = _by_hand([_values([1.5, 2.5])], [_stamps([10, 20])])
        frame.append(_by_hand(values, [_stamps(stamps)]))
        df = frame.to_df()
        assert _index(df) == [10, 20, *stamps]
        assert _cells(df) == {"d": want}

    @pytest.mark.parametrize(
        ("values", "times"),
        [
            pytest.param(
                _values([2.5, 3.5, 4.5, 5.5], 2),
                [_stamps([1, 2, 3, 4]), _stamps([7, 8], 6)],
                id="a gap in the time",
            ),
            pytest.param(
                _values([2.5, 3.5, 4.5, 5.5, 6.5], 2),
                [_stamps([1, 2, 3, 4]), _stamps([7, 8], 6)],
                id="stamps on both sides of a gap",
            ),
            pytest.param(
                _values([1.5, 2.5, 3.5]), [_stamps([18, 19, 20], 17)], id="a later time"
            ),
            pytest.param(
                _values([9.5], stretch=1), [_stamps([1, 2, 3])], id="another stretch"
            ),
            pytest.param(_values([1.0]), [_stamps([])], id="an empty time series"),
            pytest.param(
                _values([9.0], 1, step=2),
                [_stamps([5, 7], step=2)],
                id="between alignments",
            ),
        ],
    )
    def test_no_time_at_alignments(
        self, values: sy.Series, times: list[sy.Series]
    ) -> None:
        """Should fail for samples at alignments that the time of their clock does not
        hold."""
        frame = _read([values], times)
        self.expect_untimed(frame, values)
        for held in (frame, _by_hand([values], times)):
            with pytest.raises(
                ValueError,
                match=r"^A channel has samples at alignments its time does not hold\.$",
            ):
                held.to_df()

    @staticmethod
    def expect_untimed(frame: sy.Frame, series: sy.Series) -> None:
        reason = (
            r"\. The read marked it untimed, or its stamps are in another frame of the "
            r"read\.$"
        )
        with pytest.raises(
            sy.NotFoundError, match=rf"^The frame holds no time for d{reason}"
        ):
            frame.time(3)
        with pytest.raises(
            sy.NotFoundError, match=rf"^The frame holds no time for the series{reason}"
        ):
            frame.time(series)

    def test_no_time(self) -> None:
        """Should fail for a channel whose time the frame does not hold, and say so for
        one whose samples came with none."""
        values = _values([1.0])
        self.expect_untimed(_read([values], []), values)
        with pytest.raises(
            sy.NotFoundError,
            match=r"^The frame holds no time for d, because its samples came with "
            r"none$",
        ):
            _read([_values([1.0], clock=0)], []).time(3)

    def test_label_time(self) -> None:
        """Should read "time" as the name of a channel, never as the time."""
        frame = _read([_values([1.0])], [_stamps([5])])
        assert len(frame["time"]) == 0
        assert frame.get("time") is None
        frame.names = {3: "time"}
        assert list(frame["time"]) == [1.0]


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
    k = np.arange(first, first + count, dtype=np.int64)
    at = 100 + 2 * first
    values = sy.Series(k.astype(np.float64), alignment=at, clock=clock)
    times = sy.Series(
        k * _SECOND, data_type=sy.DataType.TIMESTAMP, alignment=at, clock=clock
    )
    scope_alignments([values, times])
    return values, times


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
