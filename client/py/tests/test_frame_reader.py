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
import re
import uuid
from collections.abc import Callable, Iterator, Mapping, Sequence
from contextlib import contextmanager
from typing import Any

import numpy as np
import pandas as pd
import pytest
from nptdms import TdmsChannel, TdmsFile, TdmsGroup, types
from pydantic import BaseModel

import synnax as sy
from freighter import Middleware
from synnax.channel.payload import Payload
from synnax.channel.retrieve import Retriever
from synnax.framer.reader import Reader
from tests.channel import create_stored
from tests.framer import ChannelUnaryClient
from tests.user import create_user_client
from x.exceptions import Registry
from x.fs import FilePath
from x.strings import random_name
from x.telem import CrudeSeries, CrudeTimeRange, seconds_linspace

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


class _RecordingFileTransport:
    """Records each read request, and answers a read with no samples."""

    def __init__(self) -> None:
        self.requests: list[dict[str, Any]] = []

    def use(self, *middleware: Middleware) -> None:
        raise NotImplementedError

    def upload[R: BaseModel](
        self,
        target: str,
        req: FilePath,
        res_t: type[R],
        *,
        params: Mapping[str, object] | None = None,
        content_type: str | None = None,
    ) -> R:
        raise NotImplementedError

    def download(self, target: str, req: BaseModel, *, dest: FilePath) -> None:
        self.requests.append(req.model_dump())

    @contextmanager
    def stream(
        self, target: str, req: BaseModel, *, accept: str
    ) -> Iterator[Iterator[bytes]]:
        self.requests.append(req.model_dump())
        yield iter([bytes([1, 0, 0, 0, 0])])


_FIRST = {"start": 1, "end": 2}
_SECOND = {"start": 3, "end": 4}


@pytest.mark.framer
@pytest.mark.reader
class TestReaderTimeRanges:
    @pytest.fixture
    def transport(self) -> _RecordingFileTransport:
        return _RecordingFileTransport()

    @pytest.fixture
    def reader(self, transport: _RecordingFileTransport) -> Reader:
        ch = Payload(key=1, name="a", data_type=sy.DataType.FLOAT64)
        return Reader(
            retriever=Retriever(client=ChannelUnaryClient([ch])),
            file_transport=transport,
            registry=Registry(),
        )

    @pytest.mark.parametrize(
        ("tr", "sent"),
        [
            (sy.TimeRange(1, 2), [_FIRST]),
            ((1, 2), [_FIRST]),
            ((1, np.datetime64(1, "s")), [{"start": 1, "end": 10**9}]),
            (_FIRST, [_FIRST]),
            ([sy.TimeRange(1, 2), (3, 4)], [_FIRST, _SECOND]),
            ((sy.TimeRange(1, 2), sy.TimeRange(3, 4)), [_FIRST, _SECOND]),
            (((1, 2), (3, 4)), [_FIRST, _SECOND]),
            ((_FIRST, _SECOND), [_FIRST, _SECOND]),
            ([(1, 2)], [_FIRST]),
            ([], []),
            ((), []),
        ],
    )
    def test_crude(
        self,
        reader: Reader,
        transport: _RecordingFileTransport,
        tr: CrudeTimeRange | Sequence[CrudeTimeRange],
        sent: list[dict[str, int]],
    ) -> None:
        """Should read a tuple as one time range, unless its items are time ranges."""
        reader.read(tr, 1)
        reader.read_csv(tr, 1, dest="out.csv")
        reader.read_tdms(tr, 1, dest="out.tdms")
        assert [req["time_ranges"] for req in transport.requests] == [sent] * 3

    def test_generator(
        self, reader: Reader, transport: _RecordingFileTransport
    ) -> None:
        """Should read each time range of an iterable that runs out after one pass."""
        ranges: Any = (sy.TimeRange(s, s + 1) for s in (1, 3))
        reader.read(ranges, 1)
        assert transport.requests[0]["time_ranges"] == [_FIRST, _SECOND]

    @pytest.mark.parametrize("tr", [[1, 2], [sy.TimeRange(1, 2), 3], "2026-12-31"])
    def test_not_a_time_range(
        self, reader: Reader, transport: _RecordingFileTransport, tr: Any
    ) -> None:
        """Should refuse a sequence that holds a timestamp, and send no request."""
        with pytest.raises(sy.ValidationError, match=r"\(start, end\) tuple"):
            reader.read(tr, 1)
        assert transport.requests == []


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

    def test_read_channel_object_untimed(
        self,
        written: sy.Channel,
        client: sy.Synnax,
        sent_untimed: list[list[int]],
    ) -> None:
        """Should send the key of a single channel object read as untimed"""
        client.read(sy.TimeRange.MAX, written)
        assert sent_untimed == [[written.key]]

    @pytest.mark.parametrize("form", ["key", "name", "channel"])
    def test_read_one_channel(
        self, written: sy.Channel, client: sy.Synnax, form: str
    ) -> None:
        """Should return a MultiSeries for a single channel, key, or name"""
        refs: dict[str, sy.channel.Key | str | sy.Channel] = {
            "key": written.key,
            "name": written.name,
            "channel": written,
        }
        ref = refs[form]
        series = client.read(sy.TimeRange.MAX, ref)
        assert isinstance(series, sy.MultiSeries)
        assert np.array_equal(series, np.arange(10, dtype=np.float64))

    @pytest.mark.parametrize("form", [list, tuple])
    @pytest.mark.parametrize("by_name", [False, True])
    def test_read_channels(
        self,
        written: sy.Channel,
        client: sy.Synnax,
        form: type[list[Any]] | type[tuple[Any, ...]],
        by_name: bool,
    ) -> None:
        """Should return a Frame for a list or a tuple, keyed as the read names the
        channel, that finds the channel and its time by key and by name"""
        ref = written.name if by_name else written.key
        frame = client.read(sy.TimeRange.MAX, form([ref]))
        assert isinstance(frame, sy.Frame)
        assert frame.channels == [ref]
        stamps = seconds_linspace(1, count=10)
        for lookup in (written.key, written.name):
            assert lookup in frame
            assert np.array_equal(frame[lookup], np.arange(10, dtype=np.float64))
            assert list(frame.time(lookup)) == list(stamps)
        df = frame.to_df()
        assert list(df.columns) == [written.name]
        assert df.index.name == "time"
        assert np.array_equal(df[written.name], np.arange(10, dtype=np.float64))
        times = pd.to_datetime(np.array(stamps, dtype=np.int64), unit="ns", utc=True)
        assert list(df.index) == list(times)

    @pytest.mark.parametrize("form", [list, tuple])
    def test_read_keys_and_names(
        self,
        written: sy.Channel,
        client: sy.Synnax,
        form: type[list[Any]] | type[tuple[Any, ...]],
    ) -> None:
        """Should read a list or a tuple that mixes keys and names"""
        other = create_stored(client, sy.DataType.INT64)
        other.write(1 * sy.TimeSpan.SECOND, [7], time=seconds_linspace(1, count=1))
        f = client.read(sy.TimeRange.MAX, form([other.key, written.name]))
        assert isinstance(f, sy.Frame)
        assert f.channels == [other.key, written.name]
        assert list(f[other.key]) == [7]
        assert np.array_equal(f[written.name], np.arange(10, dtype=np.float64))

    def test_read_by_path_to_df(self, client: sy.Synnax) -> None:
        """Should index the DataFrame of a read by path by time, and find the channel
        and its time by key and by bare name.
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
        for lookup in (data_ch.key, data_ch.name):
            assert lookup in fr
            assert list(fr[lookup]) == [1.0, 2.0, 3.0]
            assert list(fr.time(lookup)) == list(stamps)
        df = fr.to_df()
        assert list(df.columns) == [path]
        assert df.index.name == "time"
        assert df[path].tolist() == [1.0, 2.0, 3.0]
        times = pd.to_datetime(np.array(stamps, dtype=np.int64), unit="ns", utc=True)
        assert list(df.index) == list(times)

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

    def test_times_with_data(self, written: sy.Channel, client: sy.Synnax) -> None:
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
        strings = ["", "a", "naïve café", "it's", "x" * 1000]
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
        """Should return no samples for a channel with no data in the range"""
        key = stored_channel.key
        assert len(client.read(sy.TimeRange.MAX, key)) == 0
        assert len(client.read(sy.TimeRange.MAX, [key])[key]) == 0


def _write(
    client: sy.Synnax, ch: sy.Channel, data: Sequence[float], *, first: int = 1
) -> None:
    """Writes data to ch, one second apart, from second first."""
    stamps = seconds_linspace(first, count=len(data))
    client.write(stamps[0], {"time": stamps, ch.key: list(data)})


@pytest.mark.framer
@pytest.mark.reader
class TestReadLatest:
    @pytest.mark.parametrize(
        ("stored", "n", "want"),
        [
            (range(1, 11), 3, [8, 9, 10]),
            (range(1, 11), 0, []),
            (range(1, 11), -5, []),
            (range(1, 6), 1_000_000, [1, 2, 3, 4, 5]),
            ([42], 1, [42]),
            ([], 5, []),
        ],
    )
    def test_newest_samples(
        self,
        stored: Sequence[float],
        n: int,
        want: list[float],
        stored_channel: sy.Channel,
        client: sy.Synnax,
    ) -> None:
        """Should read at most n samples, up to the newest one, as a MultiSeries for
        one channel and as a Frame with their time for a list"""
        ch = stored_channel
        if len(stored) > 0:
            _write(client, ch, list(stored))
        for ref in (ch.key, ch.name):
            latest = client.read_latest(ref, n=n)
            assert isinstance(latest, sy.MultiSeries)
            assert list(latest) == want
            frame = client.read_latest([ref], n=n)
            assert isinstance(frame, sy.Frame)
            assert list(frame[ref]) == want
            if len(want) > 0:
                assert frame.channels == [ref]
                first = len(stored) - len(want) + 1
                stamps = seconds_linspace(first, count=len(want))
                assert list(frame.time(ref)) == list(stamps)

    def test_channel_object(
        self, stored_channel: sy.Channel, client: sy.Synnax
    ) -> None:
        """Should read a MultiSeries for one channel object, and a Frame for a list of
        one"""
        _write(client, stored_channel, [1, 2, 3])
        latest = client.read_latest(stored_channel, n=2)
        assert isinstance(latest, sy.MultiSeries)
        assert list(latest) == [2, 3]
        frame = client.read_latest([stored_channel], n=2)
        assert isinstance(frame, sy.Frame)
        assert list(frame[stored_channel.key]) == [2, 3]

    def test_default_count(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should read one sample when no count is given"""
        _write(client, stored_channel, [1, 2, 3])
        assert list(client.read_latest(stored_channel.key)) == [3]

    def test_across_a_gap(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should count back across a gap in the data"""
        _write(client, stored_channel, [1, 2, 3])
        _write(client, stored_channel, [10, 11, 12], first=10)
        assert list(client.read_latest(stored_channel.key, n=4)) == [3, 10, 11, 12]

    def test_channels_of_other_lengths(self, client: sy.Synnax) -> None:
        """Should read the newest samples of each channel of a list that mixes keys and
        names, and all of a channel that holds fewer"""
        long, short = (create_stored(client, sy.DataType.FLOAT32) for _ in range(2))
        _write(client, long, list(range(1, 21)))
        _write(client, short, list(range(100, 105)))
        frame = client.read_latest([long.key, short.name], n=10)
        assert frame.channels == [long.key, short.name]
        assert list(frame[long.key]) == list(range(11, 21))
        assert list(frame[short.name]) == list(range(100, 105))


def _held(first: int, last: int) -> sy.TimeRange:
    """The time range of samples from the second first to the second last."""
    return sy.TimeRange(
        sy.Timestamp(first * sy.TimeSpan.SECOND),
        sy.Timestamp(last * sy.TimeSpan.SECOND) + sy.TimeSpan.NANOSECOND,
    )


@pytest.mark.framer
@pytest.mark.reader
class TestTimesWithData:
    def test_each_write(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should give a time range for each write, cut to the time range asked for"""
        ch = stored_channel
        for start in (5, 50):
            _write(client, ch, [0, 1, 2], first=start)
        assert client.times_with_data(sy.TimeRange.MAX, ch.key) == [
            _held(5, 7),
            _held(50, 52),
        ]
        cut = sy.TimeRange(6 * sy.TimeSpan.SECOND, 40 * sy.TimeSpan.SECOND)
        assert client.times_with_data(cut, ch.name) == [_held(6, 7)]

    def test_no_samples(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should give no time ranges for a channel with no stored samples"""
        assert client.times_with_data(sy.TimeRange.MAX, stored_channel.key) == []

    def test_calculated(self, stored_channel: sy.Channel, client: sy.Synnax) -> None:
        """Should refuse a calculated channel"""
        calculated = client.calculations.create(
            name=f"{stored_channel.name}_doubled",
            expression=f"return {stored_channel.name} * 2",
        )
        with pytest.raises(sy.ValidationError, match="stores no samples"):
            client.times_with_data(sy.TimeRange.MAX, calculated.output)

    def test_no_channel(self, client: sy.Synnax) -> None:
        """Should refuse a name that no channel has"""
        with pytest.raises(sy.NotFoundError):
            client.times_with_data(sy.TimeRange.MAX, "no_such_channel")


@pytest.mark.framer
class TestLookup:
    @pytest.mark.parametrize("text", ["{}", "00{}"])
    def test_text_of_a_key(
        self,
        client: sy.Synnax,
        stored_channel: sy.Channel,
        virtual_channel: sy.Channel,
        text: str,
    ) -> None:
        """Should refuse the text of a key in each call, alone and beside a channel it
        finds, since text is only a path, and take the key."""
        ch = stored_channel
        start = sy.Timestamp(sy.TimeSpan.SECOND)
        _write(client, ch, [1])
        ref = text.format(ch.key)
        calls: list[Callable[[], object]] = [
            lambda: client.read(sy.TimeRange.MAX, ref),
            lambda: client.read(sy.TimeRange.MAX, [ref]),
            lambda: client.read(sy.TimeRange.MAX, [virtual_channel.key, ref]),
            lambda: client.read_latest(ref),
            lambda: client.open_streamer([ref]),
            lambda: client.open_writer(start, [ref]),
        ]
        for call in calls:
            with pytest.raises(
                sy.NotFoundError, match=re.escape(f"{ref} does not exist")
            ):
                call()
        assert list(client.read(sy.TimeRange.MAX, [ch.key])[ch.key]) == [1]
        assert list(client.read_latest(ch.key)) == [1]


@pytest.mark.framer
@pytest.mark.access
class TestTimeAccess:
    """Reads by a caller that may read a calculation and its input alone."""

    @pytest.fixture
    def calculated(self, client: sy.Synnax) -> tuple[sy.Channel, sy.Channel, sy.Synnax]:
        """The input, the calculation, and the client of the caller."""
        data = create_stored(client, sy.DataType.FLOAT64)
        calc = client.channels.retrieve(
            client.calculations.create(
                name=f"test_{random_name()}", expression=f"return {data.name} * 2"
            ).output
        )
        _write(client, data, [0, 1, 2, 3, 4])
        role = client.access.roles.create(sy.Role(name=f"time_{random_name()}"))
        client.access.policies.create(
            sy.Policy(
                name=f"calculation {uuid.uuid4()}",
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
        return data, calc, create_user_client(client, role.key)[1]

    def test_read(self, calculated: tuple[sy.Channel, sy.Channel, sy.Synnax]) -> None:
        """Should read the samples of a calculation with their time."""
        _, calc, caller = calculated
        fr = caller.read(sy.TimeRange.MAX, [calc.key])
        assert list(fr[calc.key]) == [0, 2, 4, 6, 8]
        assert list(fr.time(calc.key)) == list(seconds_linspace(1, count=5))
        assert isinstance(fr.to_df().index, pd.DatetimeIndex)

    def test_stream(
        self,
        calculated: tuple[sy.Channel, sy.Channel, sy.Synnax],
        client: sy.Synnax,
    ) -> None:
        """Should stream the samples of a calculation with their time."""
        data, calc, caller = calculated
        stamp = sy.Timestamp.now()
        with (
            caller.open_streamer([calc.key]) as streamer,
            client.open_writer(stamp, data.key) as w,
        ):
            w.write({"time": stamp, data.key: 3.0})
            live = streamer.read(timeout=20)
        assert live is not None
        assert list(live[calc.key]) == [6]
        assert list(live.time(calc.key)) == [stamp]
