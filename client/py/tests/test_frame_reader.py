#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
import json
import pathlib
import uuid
from typing import Any

import numpy as np
import pandas as pd
import pytest
from nptdms import TdmsChannel, TdmsFile, TdmsGroup, types

import synnax as sy
from tests.user import create_user_client
from x.strings import random_name
from x.telem import seconds_linspace

_TDMS_EPOCH_OFFSET = 2082844800

_TDMS_TYPES: dict[sy.DataType, type[types.TdmsType]] = {
    sy.DataType.INT8: types.Int8,
    sy.DataType.INT16: types.Int16,
    sy.DataType.INT32: types.Int32,
    sy.DataType.INT64: types.Int64,
    sy.DataType.UINT8: types.Uint8,
    sy.DataType.UINT16: types.Uint16,
    sy.DataType.UINT32: types.Uint32,
    sy.DataType.UINT64: types.Uint64,
    sy.DataType.FLOAT32: types.SingleFloat,
    sy.DataType.FLOAT64: types.DoubleFloat,
    sy.DataType.BOOLEAN: types.Boolean,
    sy.DataType.TIMESTAMP: types.TimeStamp,
    sy.DataType.STRING: types.String,
    sy.DataType.JSON: types.String,
    sy.DataType.UUID: types.String,
    sy.DataType.BYTES: types.String,
}


def _create_index(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=f"test_{random_name()}_time",
        is_index=True,
        data_type=sy.DataType.TIMESTAMP,
    )


def _read_tdms(
    client: sy.Synnax,
    channels: list[sy.Channel],
    dest: pathlib.Path,
    reduction: sy.StrideReduction | None = None,
) -> TdmsFile:
    client.read_tdms(
        sy.TimeRange.MAX, [ch.key for ch in channels], dest=dest, reduction=reduction
    )
    return TdmsFile.read(dest, raw_timestamps=True)


def _tdms_timestamps(ch: TdmsChannel) -> list[int]:
    """Decodes a timestamp channel to nanoseconds since the Unix epoch, rounding each
    fraction down."""
    data = ch[:]
    return [
        (int(s) - _TDMS_EPOCH_OFFSET) * 10**9 + (int(f) * 10**9 >> 64)
        for s, f in zip(data["seconds"], data["second_fractions"], strict=True)
    ]


def _tdms_group(file: TdmsFile, ch: sy.Channel) -> TdmsGroup:
    [group] = [g for g in file.groups() if g.name == ch.name]
    return group


def _tdms_time_group(file: TdmsFile) -> TdmsGroup:
    [group] = [g for g in file.groups() if g.name == "time"]
    return group


def _tdms_segment_count(content: bytes) -> int:
    """Counts the segments of a TDMS file, checking that each lead-in points at the
    next and that the last ends the file."""
    pos, count = 0, 0
    while pos < len(content):
        assert content[pos : pos + 4] == b"TDSm"
        pos += 28 + int.from_bytes(content[pos + 12 : pos + 20], "little")
        count += 1
    assert pos == len(content)
    return count


@pytest.mark.framer
@pytest.mark.reader
class TestReader:
    @pytest.fixture
    def written_pair(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> tuple[sy.Channel, sy.Channel]:
        idx_ch, data_ch = indexed_pair
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=indexed_pair
        ) as w:
            w.write(
                {
                    idx_ch.key: seconds_linspace(1, count=10),
                    data_ch.key: np.arange(10, dtype=np.float64),
                }
            )
            w.commit()
        return idx_ch, data_ch

    @pytest.fixture
    def sent_untimed(
        self, client: sy.Synnax, monkeypatch: pytest.MonkeyPatch
    ) -> list[list[int]]:
        """The untimed keys of each read request the client sends."""
        sent: list[list[int]] = []
        file = client._reader._file
        stream = file.stream

        def record(target: str, req: Any, *, accept: str) -> Any:
            sent.append(list(req.untimed_keys))
            return stream(target, req, accept=accept)

        monkeypatch.setattr(file, "stream", record)
        return sent

    def test_read_single_channel_untimed(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        sent_untimed: list[list[int]],
    ) -> None:
        """Should send the key of a single channel read as untimed"""
        _, data_ch = written_pair
        client.read(sy.TimeRange.MAX, data_ch.key)
        assert sent_untimed == [[data_ch.key]]

    def test_read_channels_timed(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        sent_untimed: list[list[int]],
    ) -> None:
        """Should send no untimed keys for a read of several channels"""
        idx_ch, data_ch = written_pair
        client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.key])
        assert sent_untimed == [[]]

    def test_read_by_key(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should key the frame by channel key"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.key])
        assert np.array_equal(f[data_ch.key], np.arange(10, dtype=np.float64))
        assert np.array_equal(f[idx_ch.key], seconds_linspace(1, count=10))

    def test_read_by_key_get_by_name(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should find a channel by name in a frame read by key"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.key])
        assert data_ch.name in f
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    @pytest.mark.parametrize("by_name", [True, False])
    def test_read_to_df(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        by_name: bool,
    ) -> None:
        """Should convert the frame to a DataFrame indexed by the index channel"""
        idx_ch, data_ch = written_pair
        requested = [data_ch, idx_ch]
        if by_name:
            fr = client.read(sy.TimeRange.MAX, [ch.name for ch in requested])
        else:
            fr = client.read(sy.TimeRange.MAX, [ch.key for ch in requested])
        df = fr.to_df()
        assert list(df.columns) == [data_ch.name]
        assert df.index.name == idx_ch.name
        assert np.array_equal(df[data_ch.name], np.arange(10, dtype=np.float64))
        stamps = np.array(seconds_linspace(1, count=10), dtype=np.int64)
        times = pd.to_datetime(stamps, unit="ns", utc=True)
        assert list(df.index) == list(times)

    def test_read_by_name(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should key the frame by channel name"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, [idx_ch.name, data_ch.name])
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    def test_read_keys_and_names(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should read a list that mixes keys and names"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.name])
        assert isinstance(f, sy.Frame)
        assert f.channels == [idx_ch.key, data_ch.name]
        assert np.array_equal(f[idx_ch.key], seconds_linspace(1, count=10))
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    def test_read_keys_and_names_tuple(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should read a tuple that mixes keys and names"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, (idx_ch.key, data_ch.name))
        assert isinstance(f, sy.Frame)
        assert f.channels == [idx_ch.key, data_ch.name]

    def test_read_single_key(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a MultiSeries for a single key"""
        _, data_ch = written_pair
        series = client.read(sy.TimeRange.MAX, data_ch.key)
        assert isinstance(series, sy.MultiSeries)
        assert np.array_equal(series, np.arange(10, dtype=np.float64))

    def test_read_single_name(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a MultiSeries for a single name"""
        _, data_ch = written_pair
        series = client.read(sy.TimeRange.MAX, data_ch.name)
        assert isinstance(series, sy.MultiSeries)
        assert np.array_equal(series, np.arange(10, dtype=np.float64))

    def test_read_one_key_list(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a Frame for a list with one key, with its index after it"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert isinstance(f, sy.Frame)
        assert f.channels == [data_ch.key, idx_ch.key]
        assert np.array_equal(f[data_ch.key], np.arange(10, dtype=np.float64))

    def test_read_one_name_tuple(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return a Frame for a tuple with one name, with its index after it"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, (data_ch.name,))
        assert isinstance(f, sy.Frame)
        assert f.channels == [data_ch.name, idx_ch.name]
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    @pytest.mark.parametrize("by_name", [True, False])
    def test_read_without_index_to_df(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        by_name: bool,
    ) -> None:
        """Should index the DataFrame by time when the read leaves out the index"""
        idx_ch, data_ch = written_pair
        if by_name:
            fr = client.read(sy.TimeRange.MAX, [data_ch.name])
        else:
            fr = client.read(sy.TimeRange.MAX, [data_ch.key])
        df = fr.to_df()
        assert list(df.columns) == [data_ch.name]
        assert df.index.name == idx_ch.name
        stamps = np.array(seconds_linspace(1, count=10), dtype=np.int64)
        assert list(df.index) == list(pd.to_datetime(stamps, unit="ns", utc=True))

    def test_read_time_by_channel(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should give the time of a data channel that the read names alone"""
        _, data_ch = written_pair
        fr = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert list(fr.time(data_ch.key)) == list(seconds_linspace(1, count=10))
        assert list(fr.time(data_ch.name)) == list(fr.time(data_ch.key))

    def test_read_by_path_to_df(self, client: sy.Synnax) -> None:
        """Should index the DataFrame of a read by path by time, and find each channel
        of the frame by its key.
        """
        g = client.groups.create(f"test_{random_name()}", scope="channel")
        idx_ch = client.channels.create(
            name=f"test_{random_name()}_time",
            data_type=sy.DataType.TIMESTAMP,
            is_index=True,
            group=g.key,
        )
        data_ch = client.channels.create(
            name=f"test_{random_name()}",
            data_type=sy.DataType.FLOAT64,
            index=idx_ch.key,
            group=g.key,
        )
        stamps = seconds_linspace(1, count=3)
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=[idx_ch.key, data_ch.key]
        ) as w:
            w.write({idx_ch.key: stamps, data_ch.key: [1.0, 2.0, 3.0]})
        path = f"{g.name}.{data_ch.name}"
        fr = client.read(sy.TimeRange.MAX, [path])
        assert data_ch.key in fr
        assert list(fr[data_ch.key]) == [1.0, 2.0, 3.0]
        assert list(fr.time(data_ch.key)) == list(stamps)
        df = fr.to_df()
        assert list(df.columns) == [path]
        assert df.index.name == idx_ch.name
        assert df[path].tolist() == [1.0, 2.0, 3.0]
        times = pd.to_datetime(np.array(stamps, dtype=np.int64), unit="ns", utc=True)
        assert list(df.index) == list(times)

    def test_read_by_path_finds_a_channel_by_name(self, client: sy.Synnax) -> None:
        """Should find a channel of a read by path by its bare name."""
        g = client.groups.create(f"test_{random_name()}", scope="channel")
        idx_ch, data_ch = _create_group_pair(client, g.key, f"test_{random_name()}")
        _write_pair(client, idx_ch, data_ch, [1.0, 2.0, 3.0])
        fr = client.read(sy.TimeRange.MAX, [f"{g.name}.{data_ch.name}"])
        assert data_ch.name in fr
        assert list(fr[data_ch.name]) == [1.0, 2.0, 3.0]
        assert list(fr.time(data_ch.name)) == list(fr.time(data_ch.key))

    def test_read_by_path_to_df_shared_index_name(self, client: sy.Synnax) -> None:
        """Should key two added indexes that share a name by key, so that to_df joins
        the channels of two groups on time.
        """
        time_name = f"test_{random_name()}_time"
        data_name = f"test_{random_name()}"
        g1 = client.groups.create(f"test_{random_name()}", scope="channel")
        g2 = client.groups.create(f"test_{random_name()}", scope="channel")
        i1, d1 = _create_group_pair(client, g1.key, data_name, time_name)
        i2, d2 = _create_group_pair(client, g2.key, data_name, time_name)
        _write_pair(client, i1, d1, [1.0, 2.0, 3.0])
        _write_pair(client, i2, d2, [4.0, 5.0, 6.0])
        p1, p2 = f"{g1.name}.{data_name}", f"{g2.name}.{data_name}"
        fr = client.read(sy.TimeRange.MAX, [p1, p2])
        assert fr.channels == [p1, p2, i1.key, i2.key]
        assert list(fr[i1.key]) == list(fr.time(d1.key))
        with pytest.raises(sy.MultipleFoundError):
            fr[time_name]
        df = fr.to_df()
        assert list(df.columns) == [p1, p2]
        assert df.index.name == "time"
        assert df[p1].tolist() == [1.0, 2.0, 3.0]
        assert df[p2].tolist() == [4.0, 5.0, 6.0]

    def test_read_by_path_and_shared_name_to_df(self, client: sy.Synnax) -> None:
        """Should tell a channel read by path from one with the same name read by
        name.
        """
        name = f"test_{random_name()}"
        g = client.groups.create(f"test_{random_name()}", scope="channel")
        i1, d1 = _create_group_pair(client, g.key, name)
        i2 = _create_index(client)
        d2 = client.channels.create(
            name=name, data_type=sy.DataType.FLOAT64, index=i2.key
        )
        _write_pair(client, i1, d1, [1.0, 2.0, 3.0])
        _write_pair(client, i2, d2, [4.0, 5.0, 6.0])
        path = f"{g.name}.{name}"
        fr = client.read(sy.TimeRange.MAX, [path, name])
        assert list(fr[name]) == [4.0, 5.0, 6.0]
        assert list(fr[path]) == [1.0, 2.0, 3.0]
        df = fr.to_df()
        assert df[path].tolist() == [1.0, 2.0, 3.0]
        assert df[name].tolist() == [4.0, 5.0, 6.0]

    def test_read_partial_channel_to_df(self, client: sy.Synnax) -> None:
        """Should leave a cell blank where a channel has no sample at another's time."""
        idx_ch = _create_index(client)
        full, partial = client.channels.create(
            [
                sy.Channel(
                    name=f"test_{random_name()}_{i}",
                    index=idx_ch.key,
                    data_type=sy.DataType.FLOAT64,
                )
                for i in range(2)
            ]
        )
        stamps = seconds_linspace(1, count=20)
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=[idx_ch.key, full.key]
        ) as w:
            w.write({idx_ch.key: stamps, full.key: np.arange(20, dtype=np.float64)})
            w.commit()
        with client.open_writer(start=stamps[15], channels=[partial.key]) as w:
            w.write({partial.key: np.arange(5, dtype=np.float64)})
            w.commit()
        df = client.read(sy.TimeRange.MAX, [full.key, partial.key]).to_df()
        assert list(df.columns) == [full.name, partial.name]
        assert len(df) == 20
        assert df[partial.name].isna().sum() == 15
        assert df[partial.name].dropna().tolist() == [0.0, 1.0, 2.0, 3.0, 4.0]
        assert df[partial.name].dropna().index.tolist() == df.index[15:].tolist()

    def test_read_limited_text_to_df(self, client: sy.Synnax) -> None:
        """Should not index text by time, as a limit reduces only its timestamps."""
        idx_ch = _create_index(client)
        text = client.channels.create(
            name=f"test_{random_name()}_text",
            index=idx_ch.key,
            data_type=sy.DataType.STRING,
        )
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=[idx_ch.key, text.key]
        ) as w:
            w.write(
                {
                    idx_ch.key: seconds_linspace(1, count=10),
                    text.key: [str(i) for i in range(10)],
                }
            )
            w.commit()
        fr = client.read(
            sy.TimeRange.MAX,
            [text.key],
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=5),
        )
        assert fr.channels == [text.key]
        assert len(fr.to_df()) == 10

    def test_read_requested_index_once(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should not read an index again when the read already holds it"""
        idx_ch, data_ch = written_pair
        f = client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.key])
        assert f.channels == [idx_ch.key, data_ch.key]

    def test_read_min_max_leaves_out_index(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should not read the index under a min_max reduction"""
        _, data_ch = written_pair
        f = client.read(
            sy.TimeRange.MAX,
            [data_ch.key],
            reduction=sy.LimitReduction(aggregation="min_max", point_limit=4),
        )
        assert f.channels == [data_ch.key]

    def test_read_strided(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should keep every factor-th sample under a stride"""
        _, data_ch = written_pair
        series = client.read(
            sy.TimeRange.MAX, data_ch.key, reduction=sy.StrideReduction(factor=2)
        )
        assert np.array_equal(series, np.arange(0, 10, 2, dtype=np.float64))
        assert series.series[0].alignment_multiple == 2

    def test_read_limited(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should reduce each channel to the point limit with its alignment multiple"""
        _, data_ch = written_pair
        series = client.read(
            sy.TimeRange.MAX,
            data_ch.key,
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=5),
        )
        assert np.array_equal(series, np.arange(0, 10, 2, dtype=np.float64))
        assert series.series[0].alignment_multiple == 2

    def test_read_min_max_to_df(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should not index a min_max read by time, because the extremes of a channel
        do not keep the times of the index samples"""
        idx_ch, data_ch = written_pair
        fr = client.read(
            sy.TimeRange.MAX,
            [idx_ch.key, data_ch.key],
            reduction=sy.LimitReduction(aggregation="min_max", point_limit=4),
        )
        assert fr.indexes == {}
        assert isinstance(fr.to_df().index, pd.RangeIndex)

    def test_read_decimated_to_df(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should index a decimated read by time"""
        idx_ch, data_ch = written_pair
        fr = client.read(
            sy.TimeRange.MAX,
            [idx_ch.key, data_ch.key],
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=5),
        )
        assert isinstance(fr.to_df().index, pd.DatetimeIndex)

    def test_read_csv_strided(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write every factor-th row under a stride"""
        _, data_ch = written_pair
        dest = tmp_path / "out.csv"
        client.read_csv(
            sy.TimeRange.MAX,
            data_ch.key,
            dest=dest,
            reduction=sy.StrideReduction(factor=5),
        )
        lines = dest.read_text().splitlines()
        assert lines[1:] == ["1000000000,0", "6000000000,5"]

    def test_read_csv(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write a time column and the channel to a CSV file"""
        _, data_ch = written_pair
        dest = tmp_path / "out.csv"
        client.read_csv(sy.TimeRange.MAX, data_ch.key, dest=dest)
        lines = dest.read_text().splitlines()
        assert lines[0] == f"time,{data_ch.name}"
        assert lines[1] == "1000000000,0"
        assert len(lines) == 11

    def test_read_time_ranges(
        self, written_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should read the samples of several time ranges in time order"""
        _, data_ch = written_pair
        s = client.read(
            [
                sy.TimeRange(7 * sy.TimeSpan.SECOND, 9 * sy.TimeSpan.SECOND),
                sy.TimeRange(1 * sy.TimeSpan.SECOND, 3 * sy.TimeSpan.SECOND),
                sy.TimeRange(2 * sy.TimeSpan.SECOND, 3 * sy.TimeSpan.SECOND),
            ],
            data_ch.key,
        )
        assert np.array_equal(s, np.array([0, 1, 6, 7], dtype=np.float64))

    def test_read_csv_time_ranges(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write one header and the rows of several time ranges"""
        _, data_ch = written_pair
        dest = tmp_path / "out.csv"
        client.read_csv(
            [
                sy.TimeRange(7 * sy.TimeSpan.SECOND, 9 * sy.TimeSpan.SECOND),
                sy.TimeRange(1 * sy.TimeSpan.SECOND, 3 * sy.TimeSpan.SECOND),
            ],
            data_ch.key,
            dest=dest,
        )
        assert dest.read_text().splitlines() == [
            f"time,{data_ch.name}",
            "1000000000,0",
            "2000000000,1",
            "7000000000,6",
            "8000000000,7",
        ]

    def test_read_tdms(self, client: sy.Synnax, tmp_path: pathlib.Path) -> None:
        """Should write every data type so that a TDMS reader recovers each sample"""
        index = _create_index(client)
        start = 1_700_000_000_123_456_789
        timestamps = [
            start,
            start + 1,
            start + 999_999_999,
            start + 10**9,
            start + 10**9 + 1,
        ]
        numeric: dict[sy.DataType, np.ndarray] = {}
        for it in (
            np.int8,
            np.int16,
            np.int32,
            np.int64,
            np.uint8,
            np.uint16,
            np.uint32,
            np.uint64,
        ):
            info = np.iinfo(it)
            numeric[sy.DataType(np.dtype(it))] = np.array(
                [info.min, info.min + 1, info.max // 2, info.max - 1, info.max],
                dtype=it,
            )
        for ft in (np.float32, np.float64):
            finfo = np.finfo(ft)
            numeric[sy.DataType(np.dtype(ft))] = np.array(
                [-np.inf, finfo.min, finfo.tiny, finfo.max, np.nan], dtype=ft
            )
        numeric[sy.DataType.BOOLEAN] = np.array([True, False, False, True, True])
        uuids = [
            uuid.UUID(int=0),
            uuid.UUID(int=2**128 - 1),
            *(uuid.uuid4() for _ in range(3)),
        ]
        docs: list[dict[str, object]] = [
            {},
            {"a": 1},
            {"b": [1, 2]},
            {"c": "it's"},
            {"d": None},
        ]
        payloads = [b"", b"\x00", b"\xff\xfe", b"synnax", bytes(range(256))]
        strings = ["", "a", "héllo wörld", "it's", "x" * 1000]
        text: dict[sy.DataType, tuple[sy.Series, list[str]]] = {
            sy.DataType.STRING: (
                sy.Series(strings, data_type=sy.DataType.STRING),
                strings,
            ),
            sy.DataType.JSON: (
                sy.Series(docs, data_type=sy.DataType.JSON),
                [json.dumps(d) for d in docs],
            ),
            sy.DataType.UUID: (
                sy.Series(uuids, data_type=sy.DataType.UUID),
                [str(u) for u in uuids],
            ),
            sy.DataType.BYTES: (
                sy.Series(
                    b"".join(len(p).to_bytes(4, "little") + p for p in payloads),
                    data_type=sy.DataType.BYTES,
                ),
                [base64.b64encode(p).decode() for p in payloads],
            ),
        }
        stamps = [0, 1, -1, 999_999_999, start]
        data_types = [*numeric, *text, sy.DataType.TIMESTAMP]
        channels = client.channels.create(
            [
                sy.Channel(
                    name=f"test_{random_name()}_{dt}", data_type=dt, index=index.key
                )
                for dt in data_types
            ]
        )
        by_type = {ch.data_type: ch for ch in channels}
        with client.open_writer(
            start=start, channels=[index.key, *(ch.key for ch in channels)]
        ) as w:
            w.write(
                {
                    index.key: sy.Series(timestamps, data_type=sy.DataType.TIMESTAMP),
                    **{
                        by_type[dt].key: sy.Series(v, data_type=dt)
                        for dt, v in numeric.items()
                    },
                    **{by_type[dt].key: v for dt, (v, _) in text.items()},
                    by_type[sy.DataType.TIMESTAMP].key: sy.Series(
                        stamps, data_type=sy.DataType.TIMESTAMP
                    ),
                }
            )
            w.commit()

        tdms = _read_tdms(client, channels, tmp_path / "out.tdms")

        assert tdms.tdms_version == 4713
        floats = {sy.DataType.FLOAT32, sy.DataType.FLOAT64}
        own = [ch for ch in channels if ch.data_type not in floats]
        assert tdms.groups()[0].name == "time"
        assert {g.name for g in tdms.groups()} == {"time", *(c.name for c in own)}
        [tdms_index, *tdms_channels] = _tdms_time_group(tdms).channels()
        assert tdms_index.name == "time"
        assert tdms_index.data_type is types.TimeStamp
        assert _tdms_timestamps(tdms_index) == timestamps
        by_name = {c.name: c for c in tdms_channels}
        assert by_name.keys() == {ch.name for ch in channels if ch.data_type in floats}
        for ch in own:
            tdms_time, by_name[ch.name] = _tdms_group(tdms, ch).channels()
            assert tdms_time.name == "time"
            assert _tdms_timestamps(tdms_time) == timestamps
        for dt, ch in by_type.items():
            assert by_name[ch.name].data_type is _TDMS_TYPES[dt]
        for dt, values in numeric.items():
            read = by_name[by_type[dt].name][:]
            assert read.dtype == values.dtype
            np.testing.assert_array_equal(read, values)
        for dt, (_, expected) in text.items():
            assert by_name[by_type[dt].name][:].tolist() == expected
        tdms_stamps = by_name[by_type[sy.DataType.TIMESTAMP].name]
        assert _tdms_timestamps(tdms_stamps) == stamps

    def test_read_tdms_groups(self, client: sy.Synnax, tmp_path: pathlib.Path) -> None:
        """Should merge the rows of every index into the time group"""
        fast_index, slow_index = _create_index(client), _create_index(client)
        fast, slow = client.channels.create(
            [
                sy.Channel(
                    name=f"test_{random_name()}_fast",
                    data_type=sy.DataType.FLOAT64,
                    index=fast_index.key,
                ),
                sy.Channel(
                    name=f"test_{random_name()}_slow",
                    data_type=sy.DataType.INT32,
                    index=slow_index.key,
                ),
            ]
        )
        fast_times, slow_times = (
            seconds_linspace(1, count=10),
            seconds_linspace(2, count=3),
        )
        for index, ch, times, values in (
            (fast_index, fast, fast_times, np.arange(10, dtype=np.float64)),
            (slow_index, slow, slow_times, np.array([-1, 0, 1], dtype=np.int32)),
        ):
            with client.open_writer(start=times[0], channels=[index.key, ch.key]) as w:
                w.write({index.key: times, ch.key: values})
                w.commit()

        tdms = _read_tdms(client, [fast, slow], tmp_path / "out.tdms")

        assert {g.name for g in tdms.groups()} == {"time", slow.name}
        tdms_index, tdms_fast = _tdms_time_group(tdms).channels()
        assert (tdms_index.name, tdms_fast.name) == ("time", fast.name)
        assert _tdms_timestamps(tdms_index) == [int(t) for t in fast_times]
        np.testing.assert_array_equal(tdms_fast[:], np.arange(10, dtype=np.float64))
        tdms_time, tdms_slow = _tdms_group(tdms, slow).channels()
        assert (tdms_time.name, tdms_slow.name) == ("time", slow.name)
        assert _tdms_timestamps(tdms_time) == [int(t) for t in slow_times]
        np.testing.assert_array_equal(
            tdms_slow[:], np.array([-1, 0, 1], dtype=np.int32)
        )

    def test_read_tdms_late_channels(
        self, client: sy.Synnax, tmp_path: pathlib.Path
    ) -> None:
        """Should pair the samples of channels that start late with their
        timestamps"""
        index = _create_index(client)
        full, late_float, late_int = client.channels.create(
            [
                sy.Channel(
                    name=f"test_{random_name()}_{dt}", data_type=dt, index=index.key
                )
                for dt in (sy.DataType.FLOAT64, sy.DataType.FLOAT32, sy.DataType.INT32)
            ]
        )
        times = seconds_linspace(1, count=6)
        with client.open_writer(start=times[0], channels=[index.key, full.key]) as w:
            w.write({index.key: times[:3], full.key: np.arange(3, dtype=np.float64)})
            w.commit()
        with client.open_writer(
            start=times[3],
            channels=[index.key, full.key, late_float.key, late_int.key],
        ) as w:
            w.write(
                {
                    index.key: times[3:],
                    full.key: np.arange(3, 6, dtype=np.float64),
                    late_float.key: np.array([3, 4, 5], dtype=np.float32),
                    late_int.key: np.array([-3, -4, -5], dtype=np.int32),
                }
            )
            w.commit()

        tdms = _read_tdms(client, [full, late_float, late_int], tmp_path / "out.tdms")

        tdms_index, *tdms_floats = _tdms_time_group(tdms).channels()
        assert _tdms_timestamps(tdms_index) == [int(t) for t in times]
        by_name = {c.name: c for c in tdms_floats}
        np.testing.assert_array_equal(
            by_name[full.name][:], np.arange(6, dtype=np.float64)
        )
        np.testing.assert_array_equal(
            by_name[late_float.name][:],
            np.array([np.nan, np.nan, np.nan, 3, 4, 5], dtype=np.float32),
        )
        tdms_time, tdms_int = _tdms_group(tdms, late_int).channels()
        assert _tdms_timestamps(tdms_time) == [int(t) for t in times[3:]]
        np.testing.assert_array_equal(
            tdms_int[:], np.array([-3, -4, -5], dtype=np.int32)
        )

    def test_read_tdms_segments(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write a large read as a chain of segments"""
        index, data = indexed_pair
        timestamps = np.arange(150_000, dtype=np.int64) * 1_000_007 + 10**18
        values = np.random.default_rng(0).standard_normal(150_000)
        for part in np.array_split(np.arange(150_000), 3):
            with client.open_writer(
                start=int(timestamps[part[0]]), channels=[index.key, data.key]
            ) as w:
                w.write(
                    {
                        index.key: sy.Series(
                            timestamps[part], data_type=sy.DataType.TIMESTAMP
                        ),
                        data.key: values[part],
                    }
                )
                w.commit()
        dest = tmp_path / "out.tdms"

        tdms = _read_tdms(client, [data], dest)

        assert _tdms_segment_count(dest.read_bytes()) > 2
        tdms_index, tdms_data = _tdms_time_group(tdms).channels()
        assert _tdms_timestamps(tdms_index) == timestamps.tolist()
        np.testing.assert_array_equal(tdms_data[:], values)

    def test_read_tdms_downsampled(
        self,
        written_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should keep one sample of the channel and its time in every factor"""
        _, data = written_pair
        tdms = _read_tdms(
            client, [data], tmp_path / "out.tdms", sy.StrideReduction(factor=2)
        )
        tdms_index, tdms_data = _tdms_time_group(tdms).channels()
        assert _tdms_timestamps(tdms_index) == [
            int(t) for t in seconds_linspace(1, count=10)[::2]
        ]
        np.testing.assert_array_equal(
            tdms_data[:], np.arange(0, 10, 2, dtype=np.float64)
        )

    def test_read_tdms_empty(
        self,
        indexed_pair: tuple[sy.Channel, sy.Channel],
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should declare the time and the channel when the range holds no samples"""
        _, data = indexed_pair
        dest = tmp_path / "out.tdms"
        tdms = _read_tdms(client, [data], dest)
        assert _tdms_segment_count(dest.read_bytes()) == 1
        assert [g.name for g in tdms.groups()] == ["time"]
        channels = tdms.groups()[0].channels()
        assert [c.name for c in channels] == ["time", data.name]
        assert [len(c) for c in channels] == [0, 0]

    def test_read_empty(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return no samples when the channel has no data in the range"""
        _, data_ch = indexed_pair
        assert len(client.read(sy.TimeRange.MAX, data_ch.key)) == 0

    def test_read_empty_list(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should return an empty series for a listed channel with no data"""
        _, data_ch = indexed_pair
        f = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert len(f[data_ch.key]) == 0


def _create_group_pair(
    client: sy.Synnax, group: uuid.UUID, name: str, time_name: str | None = None
) -> tuple[sy.Channel, sy.Channel]:
    idx_ch = client.channels.create(
        name=time_name or f"test_{random_name()}_time",
        data_type=sy.DataType.TIMESTAMP,
        is_index=True,
        group=group,
    )
    data_ch = client.channels.create(
        name=name, data_type=sy.DataType.FLOAT64, index=idx_ch.key, group=group
    )
    return idx_ch, data_ch


def _write_pair(
    client: sy.Synnax, idx_ch: sy.Channel, data_ch: sy.Channel, data: list[float]
) -> None:
    with client.open_writer(
        start=1 * sy.TimeSpan.SECOND, channels=[idx_ch.key, data_ch.key]
    ) as w:
        w.write({idx_ch.key: seconds_linspace(1, count=len(data)), data_ch.key: data})


@pytest.mark.framer
@pytest.mark.access
class TestTimeAccess:
    """Reads by a caller that may read a calculation and its input, but not the index
    that holds their time."""

    @pytest.fixture
    def calculated(
        self, client: sy.Synnax
    ) -> tuple[sy.Channel, sy.Channel, sy.Channel, sy.Synnax]:
        """The index, the input, the calculation, and the client of the caller."""
        idx = _create_index(client)
        data = client.channels.create(
            name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, index=idx.key
        )
        calc = client.channels.retrieve(
            client.calculations.create(
                name=f"test_{random_name()}", expression=f"return {data.name} * 2"
            ).output
        )
        client.write(
            1 * sy.TimeSpan.SECOND,
            {idx.key: seconds_linspace(1, count=5), data.key: np.arange(5.0)},
        )
        role = client.access.roles.create(sy.Role(name=f"time_{random_name()}"))
        client.access.policies.create(
            sy.Policy(
                name="no time",
                objects=[
                    r
                    for ch in (data, calc)
                    for r in (
                        ch.resource_id,
                        sy.resource.ID(type="framer", key=str(ch.key)),
                    )
                ],
                actions=["retrieve"],
                role=role.key,
            )
        )
        return idx, data, calc, create_user_client(client, role.key)[1]

    def _expect_refused(self, fr: sy.Frame, idx: sy.Channel, calc: sy.Channel) -> None:
        denied = (
            f"^No access to the time of {calc.name}. "
            f"Its times are on channel {idx.key}. "
        )
        assert list(fr[calc.key]) == [0, 2, 4, 6, 8]
        with pytest.raises(sy.AccessDenied, match=denied):
            fr.to_df()
        with pytest.raises(sy.AccessDenied, match=denied):
            fr.time(calc.key)

    def test_read(
        self, calculated: tuple[sy.Channel, sy.Channel, sy.Channel, sy.Synnax]
    ) -> None:
        """Should read the samples, and say that their time is refused."""
        idx, _, calc, caller = calculated
        self._expect_refused(caller.read(sy.TimeRange.MAX, [calc.key]), idx, calc)

    def test_read_one(
        self, calculated: tuple[sy.Channel, sy.Channel, sy.Channel, sy.Synnax]
    ) -> None:
        """Should read one channel, which needs no time."""
        _, _, calc, caller = calculated
        assert list(caller.read(sy.TimeRange.MAX, calc.key)) == [0, 2, 4, 6, 8]

    def test_iterator(
        self, calculated: tuple[sy.Channel, sy.Channel, sy.Channel, sy.Synnax]
    ) -> None:
        """Should say that the time of an iterator's samples is refused."""
        idx, _, calc, caller = calculated
        with caller.open_iterator(sy.TimeRange.MAX, [calc.key]) as i:
            fr = sy.Frame()
            for value in i:
                fr.append(value)
        self._expect_refused(fr, idx, calc)

    @pytest.mark.asyncio
    async def test_async_iterator(
        self, calculated: tuple[sy.Channel, sy.Channel, sy.Channel, sy.Synnax]
    ) -> None:
        """Should say that the time is refused at the first question."""
        idx, _, calc, caller = calculated
        async with await caller.open_async_iterator(sy.TimeRange.MAX, [calc.key]) as i:
            fr = sy.Frame()
            async for value in i:
                fr.append(value)
        self._expect_refused(fr, idx, calc)

    def test_stream(
        self,
        calculated: tuple[sy.Channel, sy.Channel, sy.Channel, sy.Synnax],
        client: sy.Synnax,
    ) -> None:
        """Should say that the time of live samples is refused, and only to the caller
        that may not read it."""
        idx, data, calc, caller = calculated
        with (
            caller.open_streamer([calc.key]) as refused,
            client.open_streamer([calc.key]) as allowed,
            client.open_writer(sy.Timestamp.now(), [idx.key, data.key]) as w,
        ):
            w.write({idx.key: sy.Timestamp.now(), data.key: 3.0})
            live = refused.read(timeout=20)
            assert live is not None
            assert list(live[calc.key]) == [6]
            with pytest.raises(sy.AccessDenied, match=f"on channel {idx.key}"):
                live.to_df()
            timed = allowed.read(timeout=20)
            assert timed is not None
            assert len(timed.time(calc.key)) == 1

    def test_with_access(
        self,
        calculated: tuple[sy.Channel, sy.Channel, sy.Channel, sy.Synnax],
        client: sy.Synnax,
    ) -> None:
        """Should give the time to a caller that may read the index."""
        _, _, calc, _ = calculated
        df = client.read(sy.TimeRange.MAX, [calc.key]).to_df()
        assert isinstance(df.index, pd.DatetimeIndex)
        assert len(df) == 5
