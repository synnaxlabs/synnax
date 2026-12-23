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
from tests.channel import create_indexed, create_stored
from tests.user import create_user_client
from x.strings import random_name
from x.telem import CrudeSeries, seconds_linspace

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
    def written(self, stored_channel: sy.Channel, client: sy.Synnax) -> sy.Channel:
        """A channel that holds 0 to 9 at seconds 1 to 10."""
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=stored_channel
        ) as w:
            w.write(
                {
                    "time": seconds_linspace(1, count=10),
                    stored_channel.key: np.arange(10, dtype=np.float64),
                }
            )
            w.commit()
        return stored_channel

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
        written: sy.Channel,
        client: sy.Synnax,
        sent_untimed: list[list[int]],
    ) -> None:
        """Should send the key of a single channel read as untimed"""
        data_ch = written
        client.read(sy.TimeRange.MAX, data_ch.key)
        assert sent_untimed == [[data_ch.key]]

    def test_read_channels_timed(
        self,
        written: sy.Channel,
        client: sy.Synnax,
        sent_untimed: list[list[int]],
    ) -> None:
        """Should send no untimed keys for a read of a list of channels"""
        other = create_stored(client, sy.DataType.FLOAT64)
        client.read(sy.TimeRange.MAX, [written.key, other.key])
        assert sent_untimed == [[]]

    def test_read_by_key(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should key the frame by channel key"""
        data_ch = written
        f = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert f.channels == [data_ch.key]
        assert np.array_equal(f[data_ch.key], np.arange(10, dtype=np.float64))
        assert np.array_equal(f.time(data_ch.key), seconds_linspace(1, count=10))

    def test_read_by_key_get_by_name(
        self, written: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should find a channel by name in a frame read by key"""
        data_ch = written
        f = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert data_ch.name in f
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    @pytest.mark.parametrize("by_name", [True, False])
    def test_read_to_df(
        self,
        written: sy.Channel,
        client: sy.Synnax,
        by_name: bool,
    ) -> None:
        """Should convert the frame to a DataFrame indexed by time"""
        data_ch = written
        fr = client.read(sy.TimeRange.MAX, [data_ch.name if by_name else data_ch.key])
        df = fr.to_df()
        assert list(df.columns) == [data_ch.name]
        assert df.index.name == "time"
        assert np.array_equal(df[data_ch.name], np.arange(10, dtype=np.float64))
        stamps = np.array(seconds_linspace(1, count=10), dtype=np.int64)
        times = pd.to_datetime(stamps, unit="ns", utc=True)
        assert list(df.index) == list(times)

    def test_read_by_name(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should key the frame by channel name"""
        data_ch = written
        f = client.read(sy.TimeRange.MAX, [data_ch.name])
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    def test_read_keys_and_names(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should read a list that mixes keys and names"""
        data_ch = written
        other = create_stored(client, sy.DataType.INT64)
        other.write(1 * sy.TimeSpan.SECOND, [7], time=seconds_linspace(1, count=1))
        f = client.read(sy.TimeRange.MAX, [other.key, data_ch.name])
        assert isinstance(f, sy.Frame)
        assert f.channels == [other.key, data_ch.name]
        assert list(f[other.key]) == [7]
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    def test_read_keys_and_names_tuple(
        self, written: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should read a tuple that mixes keys and names"""
        data_ch = written
        other = create_stored(client, sy.DataType.INT64)
        other.write(1 * sy.TimeSpan.SECOND, [7], time=seconds_linspace(1, count=1))
        f = client.read(sy.TimeRange.MAX, (other.key, data_ch.name))
        assert isinstance(f, sy.Frame)
        assert f.channels == [other.key, data_ch.name]

    def test_read_single_key(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should return a MultiSeries for a single key"""
        data_ch = written
        series = client.read(sy.TimeRange.MAX, data_ch.key)
        assert isinstance(series, sy.MultiSeries)
        assert np.array_equal(series, np.arange(10, dtype=np.float64))

    def test_read_single_name(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should return a MultiSeries for a single name"""
        data_ch = written
        series = client.read(sy.TimeRange.MAX, data_ch.name)
        assert isinstance(series, sy.MultiSeries)
        assert np.array_equal(series, np.arange(10, dtype=np.float64))

    def test_read_one_key_list(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should return a Frame for a list with one key"""
        data_ch = written
        f = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert isinstance(f, sy.Frame)
        assert f.channels == [data_ch.key]
        assert np.array_equal(f[data_ch.key], np.arange(10, dtype=np.float64))

    def test_read_one_name_tuple(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should return a Frame for a tuple with one name"""
        data_ch = written
        f = client.read(sy.TimeRange.MAX, (data_ch.name,))
        assert isinstance(f, sy.Frame)
        assert f.channels == [data_ch.name]
        assert np.array_equal(f[data_ch.name], np.arange(10, dtype=np.float64))

    def test_read_time_by_channel(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should give the time of a data channel that the read names alone"""
        data_ch = written
        fr = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert list(fr.time(data_ch.key)) == list(seconds_linspace(1, count=10))
        assert list(fr.time(data_ch.name)) == list(fr.time(data_ch.key))

    def test_read_by_path_to_df(self, client: sy.Synnax) -> None:
        """Should index the DataFrame of a read by path by time, and find each channel
        of the frame by its key.
        """
        g = client.groups.create(f"test_{random_name()}", scope="channel")
        data_ch = client.channels.create(
            name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, group=g.key
        )
        stamps = seconds_linspace(1, count=3)
        with client.open_writer(
            start=1 * sy.TimeSpan.SECOND, channels=data_ch.key
        ) as w:
            w.write({"time": stamps, data_ch.key: [1.0, 2.0, 3.0]})
        path = f"{g.name}.{data_ch.name}"
        fr = client.read(sy.TimeRange.MAX, [path])
        assert data_ch.key in fr
        assert list(fr[data_ch.key]) == [1.0, 2.0, 3.0]
        assert list(fr.time(data_ch.key)) == list(stamps)
        df = fr.to_df()
        assert list(df.columns) == [path]
        assert df.index.name == "time"
        assert df[path].tolist() == [1.0, 2.0, 3.0]
        times = pd.to_datetime(np.array(stamps, dtype=np.int64), unit="ns", utc=True)
        assert list(df.index) == list(times)

    def test_read_by_path_finds_a_channel_by_name(self, client: sy.Synnax) -> None:
        """Should find a channel of a read by path by its bare name."""
        g = client.groups.create(f"test_{random_name()}", scope="channel")
        data_ch = client.channels.create(
            name=f"test_{random_name()}", data_type=sy.DataType.FLOAT64, group=g.key
        )
        _write(client, data_ch, [1.0, 2.0, 3.0])
        fr = client.read(sy.TimeRange.MAX, [f"{g.name}.{data_ch.name}"])
        assert data_ch.name in fr
        assert list(fr[data_ch.name]) == [1.0, 2.0, 3.0]
        assert list(fr.time(data_ch.name)) == list(fr.time(data_ch.key))

    def test_read_by_path_to_df_shared_name(self, client: sy.Synnax) -> None:
        """Should join on time the channels of two groups that share a name."""
        data_name = f"test_{random_name()}"
        g1 = client.groups.create(f"test_{random_name()}", scope="channel")
        g2 = client.groups.create(f"test_{random_name()}", scope="channel")
        d1, d2 = (
            client.channels.create(
                name=data_name, data_type=sy.DataType.FLOAT64, group=g.key
            )
            for g in (g1, g2)
        )
        _write(client, d1, [1.0, 2.0, 3.0])
        _write(client, d2, [4.0, 5.0, 6.0])
        p1, p2 = f"{g1.name}.{data_name}", f"{g2.name}.{data_name}"
        fr = client.read(sy.TimeRange.MAX, [p1, p2])
        assert fr.channels == [p1, p2]
        with pytest.raises(sy.MultipleFoundError):
            fr[data_name]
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
        d1 = client.channels.create(
            name=name, data_type=sy.DataType.FLOAT64, group=g.key
        )
        d2 = client.channels.create(name=name, data_type=sy.DataType.FLOAT64)
        _write(client, d1, [1.0, 2.0, 3.0])
        _write(client, d2, [4.0, 5.0, 6.0])
        path = f"{g.name}.{name}"
        fr = client.read(sy.TimeRange.MAX, [path, name])
        assert list(fr[name]) == [4.0, 5.0, 6.0]
        assert list(fr[path]) == [1.0, 2.0, 3.0]
        df = fr.to_df()
        assert df[path].tolist() == [1.0, 2.0, 3.0]
        assert df[name].tolist() == [4.0, 5.0, 6.0]

    def test_read_partial_channel_to_df(self, client: sy.Synnax) -> None:
        """Should leave a cell blank where a channel has no sample at another's time."""
        full = create_stored(client, sy.DataType.FLOAT64)
        partial = create_stored(client, sy.DataType.FLOAT64)
        stamps = seconds_linspace(1, count=20)
        full.write(stamps[0], np.arange(20, dtype=np.float64), time=stamps)
        partial.write(stamps[15], np.arange(5, dtype=np.float64), time=stamps[15:])
        df = client.read(sy.TimeRange.MAX, [full.key, partial.key]).to_df()
        assert list(df.columns) == [full.name, partial.name]
        assert len(df) == 20
        assert df[partial.name].isna().sum() == 15
        assert df[partial.name].dropna().tolist() == [0.0, 1.0, 2.0, 3.0, 4.0]
        assert df[partial.name].dropna().index.tolist() == df.index[15:].tolist()

    def test_read_limited_text_to_df(self, client: sy.Synnax) -> None:
        """Should index each text at its own time, as a limit does not reduce text."""
        text = create_stored(client, sy.DataType.STRING)
        stamps = seconds_linspace(1, count=10)
        text.write(stamps[0], [str(i) for i in range(10)], time=stamps)
        fr = client.read(
            sy.TimeRange.MAX,
            [text.key],
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=5),
        )
        assert fr.channels == [text.key]
        df = fr.to_df()
        assert df[text.name].tolist() == [str(i) for i in range(10)]
        assert df.index.astype("int64").tolist() == [int(s) for s in stamps]

    def test_read_limited_text_beside_its_index_to_df(self, client: sy.Synnax) -> None:
        """Should number the values of a limited read that names an older index channel
        beside text, because the limit reduces the index and not the text."""
        idx, text = create_indexed(client, sy.DataType.STRING)
        stamps = seconds_linspace(1, count=10)
        text.write(stamps[0], [str(i) for i in range(10)], time=stamps)
        fr = client.read(
            sy.TimeRange.MAX,
            [idx.key, text.key],
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=5),
        )
        df = fr.to_df()
        assert isinstance(df.index, pd.RangeIndex)
        assert df[text.name].tolist() == [str(i) for i in range(10)]
        assert len(df[idx.name].dropna()) == 5

    def test_read_requested_index_once(
        self, indexed_pair: tuple[sy.Channel, sy.Channel], client: sy.Synnax
    ) -> None:
        """Should hold the index of an older channel once when the read names it."""
        idx_ch, data_ch = indexed_pair
        stamps = seconds_linspace(1, count=2)
        data_ch.write(stamps[0], [1.0, 2.0], time=stamps)
        f = client.read(sy.TimeRange.MAX, [idx_ch.key, data_ch.key])
        assert f.channels == [idx_ch.key, data_ch.key]
        assert list(f[idx_ch.key]) == list(f.time(data_ch.key)) == list(stamps)
        assert client.read(sy.TimeRange.MAX, [data_ch.key]).channels == [data_ch.key]

    def test_read_two_clocks_to_df(
        self, written: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should give each of two channels its own time, and join both in one index
        named time."""
        other = create_stored(client, sy.DataType.INT64)
        stamps = [sy.Timestamp(sy.TimeSpan.SECOND * s) for s in (2, 20)]
        other.write(stamps[0], [7, 8], time=stamps)
        fr = client.read(sy.TimeRange.MAX, [written.key, other.key])
        assert fr.channels == [written.key, other.key]
        assert list(fr.time(written.key)) == list(seconds_linspace(1, count=10))
        assert list(fr.time(other.key)) == stamps
        df = fr.to_df()
        assert df.index.name == "time"
        seconds = df.index.astype("int64") // 10**9
        assert seconds.tolist() == [*range(1, 11), 20]
        assert df[other.name].dropna().tolist() == [7, 8]
        assert df[written.name].dropna().tolist() == list(range(10))

    def test_read_strided(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should keep every factor-th sample under a stride"""
        data_ch = written
        series = client.read(
            sy.TimeRange.MAX, data_ch.key, reduction=sy.StrideReduction(factor=2)
        )
        assert np.array_equal(series, np.arange(0, 10, 2, dtype=np.float64))
        assert series.series[0].alignment_multiple == 2

    def test_read_limited(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should reduce each channel to the point limit with its alignment multiple"""
        data_ch = written
        series = client.read(
            sy.TimeRange.MAX,
            data_ch.key,
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=5),
        )
        assert np.array_equal(series, np.arange(0, 10, 2, dtype=np.float64))
        assert series.series[0].alignment_multiple == 2

    def test_read_min_max_to_df(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should not index a min_max read by time, because the extremes of a channel
        are not at the stamps of their group"""
        data_ch = written
        fr = client.read(
            sy.TimeRange.MAX,
            [data_ch.key],
            reduction=sy.LimitReduction(aggregation="min_max", point_limit=4),
        )
        assert fr.channels == [data_ch.key]
        assert len(fr.time(data_ch.key)) == len(fr[data_ch.key])
        assert isinstance(fr.to_df().index, pd.RangeIndex)

    def test_read_decimated_to_df(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should index a decimated read by time"""
        data_ch = written
        fr = client.read(
            sy.TimeRange.MAX,
            [data_ch.key],
            reduction=sy.LimitReduction(aggregation="decimate", point_limit=5),
        )
        assert isinstance(fr.to_df().index, pd.DatetimeIndex)

    def test_read_csv_strided(
        self,
        written: sy.Channel,
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write every factor-th row under a stride"""
        data_ch = written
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
        written: sy.Channel,
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write a time column and the channel to a CSV file"""
        data_ch = written
        dest = tmp_path / "out.csv"
        client.read_csv(sy.TimeRange.MAX, data_ch.key, dest=dest)
        lines = dest.read_text().splitlines()
        assert lines[0] == f"time,{data_ch.name}"
        assert lines[1] == "1000000000,0"
        assert len(lines) == 11

    def test_read_time_ranges(self, written: sy.Channel, client: sy.Synnax) -> None:
        """Should read the samples of several time ranges in time order"""
        data_ch = written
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
        written: sy.Channel,
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write one header and the rows of several time ranges"""
        data_ch = written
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
                sy.Channel(name=f"test_{random_name()}_{dt}", data_type=dt)
                for dt in data_types
            ]
        )
        by_type = {ch.data_type: ch for ch in channels}
        with client.open_writer(start=start, channels=channels) as w:
            frame: dict[int | str, CrudeSeries] = {
                "time": sy.Series(timestamps, data_type=sy.DataType.TIMESTAMP),
                by_type[sy.DataType.TIMESTAMP].key: sy.Series(
                    stamps, data_type=sy.DataType.TIMESTAMP
                ),
            }
            for dt, v in numeric.items():
                frame[by_type[dt].key] = sy.Series(v, data_type=dt)
            for dt, (s, _) in text.items():
                frame[by_type[dt].key] = s
            w.write(frame)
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
        """Should merge the rows of every channel into the time group"""
        fast, slow = client.channels.create(
            [
                sy.Channel(
                    name=f"test_{random_name()}_fast",
                    data_type=sy.DataType.FLOAT64,
                ),
                sy.Channel(
                    name=f"test_{random_name()}_slow",
                    data_type=sy.DataType.INT32,
                ),
            ]
        )
        fast_times, slow_times = (
            seconds_linspace(1, count=10),
            seconds_linspace(2, count=3),
        )
        fast.write(fast_times[0], np.arange(10, dtype=np.float64), time=fast_times)
        slow.write(slow_times[0], np.array([-1, 0, 1], dtype=np.int32), time=slow_times)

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
        full, late_float, late_int = client.channels.create(
            [
                sy.Channel(name=f"test_{random_name()}_{dt}", data_type=dt)
                for dt in (sy.DataType.FLOAT64, sy.DataType.FLOAT32, sy.DataType.INT32)
            ]
        )
        times = seconds_linspace(1, count=6)
        with client.open_writer(start=times[0], channels=full.key) as w:
            w.write({"time": times[:3], full.key: np.arange(3, dtype=np.float64)})
            w.commit()
        with client.open_writer(
            start=times[3],
            channels=[full.key, late_float.key, late_int.key],
        ) as w:
            w.write(
                {
                    "time": times[3:],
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
        stored_channel: sy.Channel,
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should write a large read as a chain of segments"""
        data = stored_channel
        timestamps = np.arange(150_000, dtype=np.int64) * 1_000_007 + 10**18
        values = np.random.default_rng(0).standard_normal(150_000)
        for part in np.array_split(np.arange(150_000), 3):
            with client.open_writer(
                start=int(timestamps[part[0]]), channels=data.key
            ) as w:
                w.write(
                    {
                        "time": sy.Series(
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
        written: sy.Channel,
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should keep one sample of the channel and its time in every factor"""
        data = written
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
        stored_channel: sy.Channel,
        client: sy.Synnax,
        tmp_path: pathlib.Path,
    ) -> None:
        """Should declare the time and the channel when the range holds no samples"""
        data = stored_channel
        dest = tmp_path / "out.tdms"
        tdms = _read_tdms(client, [data], dest)
        assert _tdms_segment_count(dest.read_bytes()) == 1
        assert [g.name for g in tdms.groups()] == ["time"]
        channels = tdms.groups()[0].channels()
        assert [c.name for c in channels] == ["time", data.name]
        assert [len(c) for c in channels] == [0, 0]

    def test_read_empty(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should return no samples when the channel has no data in the range"""
        data_ch = stored_channel
        assert len(client.read(sy.TimeRange.MAX, data_ch.key)) == 0

    def test_read_empty_list(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should return an empty series for a listed channel with no data"""
        data_ch = stored_channel
        f = client.read(sy.TimeRange.MAX, [data_ch.key])
        assert len(f[data_ch.key]) == 0


def _write(client: sy.Synnax, ch: sy.Channel, data: list[float]) -> None:
    client.write(
        1 * sy.TimeSpan.SECOND,
        {"time": seconds_linspace(1, count=len(data)), ch.key: data},
    )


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
        idx, data = create_indexed(client)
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
