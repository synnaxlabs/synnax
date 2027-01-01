#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import uuid
from collections.abc import Callable, Sequence
from types import MappingProxyType
from typing import Any
from unittest.mock import Mock

import numpy as np
import pandas as pd
import pytest

import synnax as sy
from synnax.channel.payload import Payload
from synnax.channel.retrieve import Retriever
from synnax.framer.adapter import (
    ReadFrameAdapter,
    WriteFrameAdapter,
    channels_of_write,
    check_labels_of_write,
)
from synnax.framer.client import Client
from synnax.framer.frame import FramePayload
from synnax.framer.unit import UnitParams
from synnax.framer.writer import _authority_request
from tests.framer import ChannelUnaryClient, framer_client
from x.strings import random_name

pytestmark = pytest.mark.framer


def _stored(key: int, name: str = "") -> Payload:
    return Payload(key=key, name=name or f"d{key}", data_type=sy.DataType.FLOAT64)


def _virtual(
    key: int,
    name: str = "",
    data_type: sy.DataType = sy.DataType.FLOAT64,
    unit: str = "",
) -> Payload:
    return Payload(
        key=key, name=name or f"v{key}", data_type=data_type, virtual=True, unit=unit
    )


def _frame(data: dict[int | str, list[Any]]) -> sy.Frame:
    """Returns a frame of columns that names and keys can label."""
    return sy.Frame(list(data), [sy.Series(samples) for samples in data.values()])


def _writer(
    lookups: Sequence[int | str],
    channels: list[Payload],
    *,
    clocks: Sequence[int] = (),
    groups: list[Any] | None = None,
    strict: bool = False,
    time_of: int | None = None,
    err_on_extra_chans: bool = True,
    unit: UnitParams | None = None,
) -> WriteFrameAdapter:
    """Returns the adapter of a writer open on lookups, on a Core that holds
    channels.
    """
    adapter = WriteFrameAdapter(
        retriever=Retriever(client=ChannelUnaryClient(channels)),
        strict_data_types=strict,
        err_on_extra_chans=err_on_extra_chans,
    )
    adapter.update(list(lookups), time_groups=groups, time_of=time_of, unit=unit)
    adapter.set_clocks(list(clocks))
    return adapter


def _reader(
    lookups: Sequence[int | str],
    channels: list[Payload],
    reduction: sy.Reduction | None = None,
) -> ReadFrameAdapter:
    """Returns the adapter of a read of lookups, on a Core that holds channels."""
    adapter = ReadFrameAdapter(
        Retriever(client=ChannelUnaryClient(channels)), reduction=reduction
    )
    adapter.update(list(lookups))
    return adapter


# A sy.Channel, which a client returns, and not only its payload.
_FLOAT64 = sy.Channel(
    key=10, name="float64", data_type=sy.DataType.FLOAT64, virtual=True
)
_FLOAT32 = _virtual(11, "float32", sy.DataType.FLOAT32)
_INT64 = _virtual(12, "int64", sy.DataType.INT64)
_TIMESTAMP = _virtual(13, "timestamp", sy.DataType.TIMESTAMP)
_STRING = _virtual(14, "string", sy.DataType.STRING)
_JSON = _virtual(15, "json", sy.DataType.JSON)
_UUID = _virtual(16, "uuid", sy.DataType.UUID)
_UINT64 = _virtual(17, "uint64", sy.DataType.UINT64)
_TYPED = [_FLOAT64, _FLOAT32, _INT64, _TIMESTAMP, _STRING, _JSON, _UUID, _UINT64]


def _typed_writer(*, strict: bool = False) -> WriteFrameAdapter:
    """Returns the adapter of a writer on one channel of each type of _TYPED."""
    return _writer([ch.name for ch in _TYPED], _TYPED, strict=strict)


class TestWriteFrameAdapter:
    @pytest.mark.parametrize(
        ("ch", "data", "series", "want"),
        [
            (_FLOAT64, _frame({_FLOAT64.key: [1, 2, 3]}), None, [1, 2, 3]),
            (_FLOAT64, _frame({_FLOAT64.name: [1, 2, 3]}), None, [1, 2, 3]),
            (
                _FLOAT64,
                FramePayload([_FLOAT64.key], [sy.Series([1, 2])]),
                None,
                [1, 2],
            ),
            (_FLOAT64, _FLOAT64.name, sy.Series([1, 2, 3]), [1, 2, 3]),
            (_FLOAT64, _FLOAT64.name, 1.5, [1.5]),
            (_FLOAT64, _FLOAT64.name, 1, [1]),
            (_FLOAT64, _FLOAT64, sy.Timestamp(5), [5]),
            (_FLOAT64, _FLOAT64, [1.5, 2.5, 3.5], [1.5, 2.5, 3.5]),
            (_FLOAT64, [_FLOAT64.name], [sy.Series([1, 2, 3])], [1, 2, 3]),
            (_FLOAT64, [_FLOAT64], [1.5], [1.5]),
            (_FLOAT64, {_FLOAT64.name: sy.Series([1, 2, 3])}, None, [1, 2, 3]),
            (_FLOAT64, MappingProxyType({_FLOAT64.name: [1.5]}), None, [1.5]),
            (_FLOAT64, {_FLOAT64.name: 1.5}, None, [1.5]),
            (_FLOAT64, {_FLOAT64: 1.5}, None, [1.5]),
            (_TIMESTAMP, {_TIMESTAMP.name: sy.Timestamp(5)}, None, [5]),
            (_STRING, {_STRING.name: "hello"}, None, ["hello"]),
            (_STRING, _STRING.name, "hello", ["hello"]),
            (_STRING, _STRING.name, ["hello", "world"], ["hello", "world"]),
        ],
    )
    def test_each_form(self, ch: Payload, data: Any, series: Any, want: Any) -> None:
        """Should give the samples of each form of a write the key and the data type of
        their channel."""
        frame = _typed_writer().adapt(data, series)
        assert frame.channels == [ch.key]
        assert frame.series[0].data_type == ch.data_type
        assert list(frame.series[0]) == want

    @pytest.mark.parametrize(
        ("ch", "dtype", "values"),
        [
            (_STRING, "str", ["hello", "world"]),
            (_STRING, "string", ["hello", "world"]),
            (_STRING, "object", ["hello", "world"]),
            (_JSON, "object", [{"a": 1}, {"b": 2}]),
            (_JSON, "object", [[1, 2], [3]]),
            (_JSON, "object", [1, {"a": 1}]),
            (_JSON, "object", [{"a": 1}, "s"]),
            (_JSON, "object", [{"a": 1}, None]),
            (_JSON, "object", [[1, 2], None]),
            (_UUID, "object", [uuid.uuid4(), uuid.uuid4()]),
            (_INT64, "Int64", [1, 2]),
        ],
    )
    def test_pandas_column(self, ch: Payload, dtype: str, values: list[Any]) -> None:
        """Should give a column the type of its channel through each way of passing
        it, with no conversion."""
        adapter = _typed_writer(strict=True)
        column = pd.Series(values, dtype=dtype)
        forms: list[tuple[Any, Any]] = [
            (pd.DataFrame({ch.name: column}), None),
            (sy.Frame(pd.DataFrame({ch.name: column})), None),
            ({ch.key: column}, None),
            ({ch.key: values}, None),
            (sy.Frame({ch.key: column.to_numpy()}), None),
            ([ch.key], [column]),
            (ch.key, column),
            (ch.key, values),
        ]
        for data, series in forms:
            frame = adapter.adapt(data, series)
            assert frame.channels == [ch.key]
            assert frame.series[0].data_type == ch.data_type
            assert list(frame.series[0]) == values

    @pytest.mark.parametrize("strict", [False, True])
    @pytest.mark.parametrize(
        "samples",
        [
            2**64 - 1,
            [2**64 - 1],
            [1, 2**63],
            np.uint64(2**64 - 1),
            [np.uint64(2**64 - 1)],
            np.array([1, 2**63], dtype=np.uint64),
            np.array([1, 2**63], dtype=object),
            pd.Series([1, 2**63], dtype="UInt64"),
            pd.Series([1, 2**63], dtype=object),
        ],
    )
    def test_uint64_above_int64(self, samples: Any, strict: bool) -> None:
        """Should keep an integer that only uint64 holds, in each form of a write."""
        adapter = _typed_writer(strict=strict)
        want = np.atleast_1d(np.asarray(samples, dtype=np.uint64)).tolist()
        forms: list[tuple[Any, Any]] = [
            (_UINT64.key, samples),
            ([_UINT64.key], [samples]),
            ({_UINT64.key: samples}, None),
        ]
        if not isinstance(samples, (int, np.uint64)):
            forms.append((pd.DataFrame({_UINT64.name: samples}), None))
        for data, series in forms:
            frame = adapter.adapt(data, series)
            assert frame.channels == [_UINT64.key]
            assert frame.series[0].data_type == sy.DataType.UINT64
            assert frame.series[0].to_numpy().tolist() == want

    @pytest.mark.parametrize(
        ("ch", "samples"),
        [
            (_INT64, 2**63),
            (_INT64, [1, 2**63]),
            (_UINT64, 2**64),
            (_UINT64, [-1, 2**63]),
            (_FLOAT64, 2**63),
            (_FLOAT32, [1, 2**200]),
        ],
    )
    def test_refuse_overflow(self, ch: Payload, samples: Any) -> None:
        """Should refuse an integer that the type of the channel cannot hold."""
        with pytest.raises(OverflowError):
            _typed_writer().adapt({ch.key: samples})

    @pytest.mark.parametrize(
        ("ch", "column", "want"),
        [
            (_FLOAT32, pd.Series([1, 2], dtype="Int64"), [1.0, 2.0]),
            (_JSON, pd.Series(["a", "b"], dtype="string"), ["a", "b"]),
        ],
    )
    def test_convert(self, ch: Payload, column: Any, want: list[Any]) -> None:
        """Should convert samples of another type to the type of the channel, and
        refuse them when strict."""
        frame = _typed_writer().adapt(sy.Frame({ch.key: column}))
        assert frame.series[0].data_type == ch.data_type
        assert list(frame.series[0]) == want
        with pytest.raises(sy.ValidationError, match="does not match"):
            _typed_writer(strict=True).adapt(sy.Frame({ch.key: column}))

    @pytest.mark.parametrize(
        ("data", "series", "message"),
        [
            (_FLOAT64, [[1.0, 2.0, 3.0], [4.0, 5.0, 6.0]], "but multiple series"),
            (_FLOAT64, [sy.Series([1.0, 2.0])], "but multiple series"),
            (_INT64.key, [[1, 2], [3]], "but multiple series"),
            (_FLOAT64, None, "but no data"),
            ([_FLOAT64, _FLOAT64], None, "Received 2 channels but no series"),
            ([_FLOAT64, _FLOAT64], [1.0], "Received 2 channels but 1 series"),
            ([_FLOAT64], [1, 2, 3], "Received 1 channels but 3 series"),
            ([10, 11], [[1], [2], [3]], "Received 2 channels but 3 series"),
            (_frame({"other": [1]}), None, "Channel 'other' was not provided"),
        ],
    )
    def test_refuse_form(self, data: Any, series: Any, message: str) -> None:
        """Should refuse data that does not go one series to a channel of the
        writer."""
        with pytest.raises(sy.ValidationError, match=message):
            _typed_writer().adapt(data, series)

    @pytest.mark.parametrize(
        ("ch", "dtype", "values"),
        [
            (_STRING, "str", ["a", None]),
            (_STRING, "string", ["a", None]),
            (_STRING, "object", ["a", None]),
            (_JSON, "object", ["a", np.nan]),
            (_INT64, "Int64", [1, None]),
            (_FLOAT32, None, [1.0, np.nan]),
            (_TIMESTAMP, None, [pd.Timestamp("2026-01-01"), pd.NaT]),
        ],
    )
    def test_refuse_blank_cell(
        self, ch: Payload, dtype: Any, values: list[Any]
    ) -> None:
        """Should refuse a column of a DataFrame with a blank and name it. None is a
        JSON null, so a JSON column has a blank only where it holds NaN."""
        data = pd.DataFrame({ch.name: pd.Series(values, dtype=dtype)})
        with pytest.raises(ValueError, match=f"'{ch.name}' has missing values"):
            _typed_writer().adapt(data)

    @pytest.mark.parametrize(
        ("data", "error", "message"),
        [
            (pd.DataFrame({"json": [1.0, np.nan]}), ValueError, "NaN or infinity"),
            (pd.DataFrame({"json": [1.0, np.inf]}), ValueError, "NaN or infinity"),
            (
                {"int64": pd.Series(["1", "2"], dtype="string")},
                TypeError,
                "Cannot convert a string series",
            ),
            (Exception("no data"), TypeError, "Cannot construct frame"),
        ],
    )
    def test_refuse_samples(
        self, data: Any, error: type[Exception], message: str
    ) -> None:
        """Should refuse samples that the type of the channel cannot hold, and a value
        that is no form of a write."""
        with pytest.raises(error, match=message):
            _typed_writer().adapt(data)

    def test_keep_nan(self) -> None:
        """Should keep a NaN sample of a read and of a mapping, where it is not a blank
        cell."""
        samples = sy.Series([1.0, np.nan], data_type=sy.DataType.FLOAT32)
        read = sy.Frame(FramePayload(keys=[_FLOAT32.key], series=[samples]))
        np.testing.assert_array_equal(read.to_df()[_FLOAT32.key], [1.0, np.nan])
        mapping = {_FLOAT32.key: pd.Series([1.0, np.nan])}
        for frame in (_typed_writer().adapt(read), _typed_writer().adapt(mapping)):
            np.testing.assert_array_equal(frame.series[0].to_numpy(), [1.0, np.nan])

    def test_keys_of_a_dict(self) -> None:
        """Should key the values of a dict by the channels that its labels name, for a
        writer opened by name and for one opened by key."""
        data: dict[Any, Any] = {"int64": [1], 14: ["a"], _JSON: [{"b": 2}]}
        want = {12: [1], 14: ["a"], 15: [{"b": 2}]}
        lookups: list[list[int | str]] = [["int64", "string", "json"], [12, 14, 15]]
        for opened in lookups:
            assert _writer(opened, _TYPED).adapt_dict_keys(data) == want
            frame = _writer(opened, _TYPED).adapt(data)
            assert {k: list(s) for k, s in frame.items()} == want

    def test_no_lookup(self) -> None:
        """Should look the channels up when the writer opens, and never in a write."""
        core = ChannelUnaryClient(_TYPED)
        adapter = WriteFrameAdapter(retriever=Retriever(client=core))
        adapter.update(["float64", "int64"])
        asked = list(core.requests)
        for _ in range(2):
            adapter.adapt("float64", 1.5)
            adapter.adapt(["float64", "int64"], [1.5, 2])
        assert core.requests == asked

    def test_path_column_of_a_writer_opened_by_key(self, client: sy.Synnax) -> None:
        """Should key a column by a path that names a channel of a writer opened by
        key, and refuse a column that names no channel of the writer."""
        group = client.groups.create(f"test_{random_name()}", scope="channel")
        ch = client.channels.create(
            name=f"test_{random_name()}",
            virtual=True,
            data_type=sy.DataType.FLOAT64,
            group=group.key,
        )
        adapter = WriteFrameAdapter(retriever=client.channels._retriever)
        adapter.update(ch.key)
        path = f"{group.name}.{ch.name}"
        assert adapter.adapt(_frame({path: [1.0]})).channels == [ch.key]
        for column in (ch.name, f"test_{random_name()}"):
            with pytest.raises(sy.ValidationError, match="was not provided"):
                adapter.adapt(_frame({column: [1.0]}))

    def test_refuses_channel_with_no_key(self) -> None:
        """Should refuse samples for a channel that was not created."""
        ch = Payload(name="new", data_type=sy.DataType.FLOAT64)
        with pytest.raises(sy.ValidationError, match="channel 'new' has no key"):
            _writer([1], [_stored(1)]).adapt(ch, [1.5])


# Digits that are the name of one channel, and also read as a key.
_NAMED = _virtual(65538, "65539")
_KEYED = _virtual(65539, "other")


class TestDigits:
    """Labels of digits, which can be the name of a channel or a key."""

    @pytest.mark.parametrize("ch", [_NAMED, _KEYED])
    @pytest.mark.parametrize("form", [dict, pd.DataFrame])
    def test_record_label(self, ch: Payload, form: Callable[[Any], Any]) -> None:
        """Should read a record label of digits as the name of a channel of the writer
        first, and as a key when no channel of the writer has the name."""
        adapter = _writer([ch.key], [ch])
        record = form({"65539": [1.0]})
        assert adapter.is_cached(record, is_write=True)
        assert adapter.adapt(record).channels == [ch.key]
        assert adapter.adapt_dict_keys({"65539": 3}) == {ch.key: 3}

    @pytest.mark.parametrize("form", [dict, pd.DataFrame, sy.Frame])
    def test_label_of_two_channels(self, form: Callable[[Any], Any]) -> None:
        """Should refuse a label that is the name of one channel of the writer and the
        key of another, and accept the key as a number and the name on its own."""
        adapter = _writer([_NAMED.key, _KEYED.key], [_NAMED, _KEYED])
        with pytest.raises(
            sy.ValidationError,
            match="65539 is the name of channel 65538 and the key of channel other",
        ):
            adapter.adapt(form({"65539": [1.0]}))
        assert adapter.adapt(form({65539: [1.0]})).channels == [65539]
        assert adapter.adapt("65539", sy.Series([1.0])).channels == [65538]
        alone = _writer([_NAMED.key], [_NAMED])
        assert alone.adapt(form({"65539": [1.0]})).channels == [65538]

    def test_authority(self) -> None:
        """Should read a single string of digits as a name, with no lookup, also when it
        is the key of another channel of the writer."""
        adapter = _writer([_NAMED.key, _KEYED.key], [_NAMED, _KEYED])
        assert adapter.is_cached("65539")
        request = _authority_request(adapter, "65539", 200)
        assert request.config is not None
        assert request.config.keys == [65538]

    def test_extra_table_column(self) -> None:
        """Should leave out a table column of digits that names no channel of the
        writer, or refuse it when the writer refuses extra columns."""
        ch = _virtual(65538)
        table = pd.DataFrame({"65538": [1.0], "2024": [2.0]})
        with pytest.raises(sy.ValidationError, match="Channel '2024' was not provided"):
            _writer([ch.key], [ch]).adapt(table)
        adapter = _writer([ch.key], [ch], err_on_extra_chans=False)
        assert adapter.adapt(table).channels == [65538]

    @pytest.mark.parametrize("form", [dict, pd.DataFrame, sy.Frame])
    def test_check_labels_of_write(self, form: Callable[[Any], Any]) -> None:
        """Should refuse a label of digits that is the name of a channel with another
        key, and accept the key as a number or the name in a list."""
        core = ChannelUnaryClient(
            [_virtual(65538, "1048580"), _virtual(1048590, "1048590")]
        )
        retriever = Retriever(client=core)
        with pytest.raises(
            sy.ValidationError,
            match="1048580 is the name of channel 65538, and also reads as the key",
        ):
            check_labels_of_write(retriever, form({"1048580": [1.0], "2024": [1.0]}))
        check_labels_of_write(retriever, form({"1048590": [1.0]}))
        check_labels_of_write(retriever, form({"1048600": [1.0]}))
        asked: list[list[int | str]] = [["1048580"], ["1048590"], ["1048600"]]
        assert core.requests == asked
        check_labels_of_write(retriever, form({1048580: [1.0], "2024": [1.0]}))
        check_labels_of_write(retriever, ["1048580"])
        check_labels_of_write(retriever, "1048580")
        assert core.requests == asked

    @staticmethod
    def client(*channels: Payload) -> tuple[Client, Any]:
        """Returns a client over channels, and the mock transport of its writers."""
        stream = Mock()
        client = framer_client(
            stream_client=stream,
            async_client=Mock(),
            unary=ChannelUnaryClient(list(channels)),
        )
        return client, stream

    @pytest.mark.parametrize("form", [dict, pd.DataFrame])
    def test_one_shot_write_of_a_name(self, form: Callable[[Any], Any]) -> None:
        """Should write to the channel that a label below every key names, except 0,
        which is the key of a channel that was never created."""
        client, stream = self.client(_virtual(65538, "2024"), _virtual(65540, "0"))
        with pytest.raises(sy.NotFoundError, match="0"):
            client.write(0, form({"0": [1.0]}))
        assert stream.mock_calls == []
        send = stream.with_codec.return_value.stream.return_value.send
        send.side_effect = ConnectionError("sent")
        with pytest.raises(ConnectionError, match="sent"):
            client.write(0, form({"2024": [1.0]}))
        (request,) = send.call_args.args
        assert request.config.keys == [65538]

    @pytest.mark.parametrize("form", [dict, pd.DataFrame, sy.Frame])
    @pytest.mark.parametrize("others", [[], [_virtual(1048580, "other")]])
    def test_one_shot_write_of_the_name_of_another_channel(
        self, form: Callable[[Any], Any], others: list[Payload]
    ) -> None:
        """Should fail and open no stream when a label of digits is the name of a
        channel with another key, also when no channel has the key."""
        client, stream = self.client(_virtual(65538, "1048580"), *others)
        with pytest.raises(
            sy.ValidationError, match="1048580 is the name of channel 65538"
        ):
            client.write(0, form({"1048580": [1.0]}))
        assert stream.mock_calls == []


def _columns(frame: sy.Frame) -> dict[int | str, list[Any]]:
    """Returns the samples of each channel of a frame that holds each once."""
    assert len(set(frame.channels)) == len(frame.channels)
    return {
        k: s.to_numpy().astype("int64").tolist()
        if s.data_type == sy.DataType.TIMESTAMP
        else s.to_numpy().tolist()
        for k, s in zip(frame.channels, frame.series, strict=True)
    }


class TestWriteTime:
    """The reserved "time" key of a write."""

    @pytest.mark.parametrize(
        ("data", "series"),
        [
            ({"time": [5, 6], 3: [1.0, 2.0]}, None),
            (["time", 3], [[5, 6], [1.0, 2.0]]),
            ((3, "time"), [[1.0, 2.0], [5, 6]]),
            (pd.DataFrame({"time": [5, 6], 3: [1.0, 2.0]}), None),
            (_frame({"time": [5, 6], 3: [1.0, 2.0]}), None),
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
        adapter = _writer([3], [_stored(3)], clocks=[1])
        frame = adapter.adapt(data, series)
        assert _columns(frame) == {3: [1.0, 2.0], 1: [5, 6]}
        time = frame.series[frame.channels.index(1)]
        assert time.data_type == sy.DataType.TIMESTAMP
        assert time.clock == 1
        adapter.codec.encode(frame)

    def test_several_series(self) -> None:
        """Should send each series of a frame that holds many for a channel."""
        adapter = _writer([3], [_stored(3)], clocks=[1])
        written = _frame({"time": [5], 3: [1.0]})
        written.append(_frame({"time": [6], 3: [2.0]}))
        frame = adapter.adapt(written)
        assert [list(s) for s in frame[1].series] == [[5], [6]]
        assert [list(s) for s in frame[3].series] == [[1.0], [2.0]]

    @pytest.mark.parametrize("parts", [0, 1, 2])
    @pytest.mark.parametrize("is_array", [False, True])
    def test_read_with_gaps(self, parts: int, is_array: bool) -> None:
        """Should send the time and the samples of a read as one series each, under the
        clock of the writer, for a read of no samples and of several series too."""
        adapter = _writer([3], [_stored(3)], clocks=[1], strict=True)
        time = sy.MultiSeries(
            [
                sy.Series([sy.Timestamp(2 * i), sy.Timestamp(2 * i + 1)], clock=77)
                for i in range(parts)
            ]
        )
        samples = sy.MultiSeries(
            [sy.Series([2.0 * i, 2.0 * i + 1], clock=77) for i in range(parts)]
        )
        data: Any = {"time": time, 3: samples.to_numpy() if is_array else samples}
        frame = adapter.adapt(data)
        want = list(range(2 * parts))
        assert _columns(frame) == {3: want, 1: want}
        assert frame.series[frame.channels.index(1)].clock == 1
        adapter.codec.encode(frame)

    def test_text_with_gaps(self) -> None:
        """Should join samples of variable length."""
        text = Payload(key=3, name="d3", data_type=sy.DataType.STRING)
        samples = sy.MultiSeries([sy.Series(["a", "bcd"]), sy.Series(["ef"])])
        data: Any = {"time": [5, 6, 7], 3: samples}
        frame = _writer([3], [text], clocks=[1]).adapt(data)
        assert list(frame[3]) == ["a", "bcd", "ef"]

    @pytest.mark.parametrize(
        ("groups", "clocks", "data", "want"),
        [
            (None, [9], {"time": [5], 3: [1], 4: [2]}, {3: [1], 4: [2], 9: [5]}),
            ([[3, 8], [4], [5]], [1, 2, 1], {"time": [5], 3: [1]}, {3: [1], 1: [5]}),
            ([[3, 8], [4], [5]], [1, 2, 1], {"time": [5], 4: [1]}, {4: [1], 2: [5]}),
            (
                [[3, 8], [4], [5]],
                [1, 2, 1],
                {"time": [5], 3: [1], 4: [2], 5: [3]},
                {3: [1], 4: [2], 5: [3], 1: [5], 2: [5]},
            ),
            ([[3, 8], [4], [5]], [1, 2, 1], {"time": [5], 8: [1]}, {8: [1], 1: [5]}),
        ],
    )
    def test_groups(
        self,
        groups: list[Any] | None,
        clocks: list[int],
        data: Any,
        want: dict[int, list[Any]],
    ) -> None:
        """Should send the time once under each clock that the Core returned for the
        groups of the write, where two groups can share a clock, and under the one
        clock of a writer with no groups."""
        keys = [3, 4, 5, 8]
        adapter = _writer(
            keys, [_stored(k) for k in keys], clocks=clocks, groups=groups
        )
        assert _columns(adapter.adapt(data)) == want

    @pytest.mark.parametrize("groups", [None, [[4, 3]]])
    @pytest.mark.parametrize(
        ("data", "series", "message"),
        [
            ({"time": [5]}, None, "use its key"),
            (pd.DataFrame({"time": [5]}), None, "use its key"),
            ("time", [5], "use its key"),
            ({"time": [5], 4: [1.0]}, None, "use its key"),
            ({"time": ["a"], 3: [1.0]}, None, "cannot hold string samples"),
            (
                {"time": sy.MultiSeries([sy.Series([1]), sy.Series([2.0])]), 3: [1, 2]},
                None,
                "several data types: int64, flo",
            ),
            (
                {"time": [5, 6], 3: sy.MultiSeries([sy.Series([1]), sy.Series([2.0])])},
                None,
                "several data types: int64, flo",
            ),
            ({"time": [5], 8: [1.0]}, None, r"^keys: frame has extra keys \{8\}$"),
        ],
    )
    def test_refuse(
        self, groups: list[Any] | None, data: Any, series: Any, message: str
    ) -> None:
        """Should refuse a time with no stored channel to time, of text, or of several
        types, which can change a time, and name a channel that the writer does not
        hold. A group can hold a virtual channel, which has no time."""
        adapter = _writer([4, 3], [_virtual(4), _stored(3)], clocks=[1], groups=groups)
        with pytest.raises(sy.ValidationError, match=message):
            adapter.adapt(data, series)

    def test_strict(self) -> None:
        """Should refuse a time of another data type when strict."""
        adapter = _writer([3], [_stored(3)], clocks=[1], strict=True)
        data: Any = {"time": np.array([5.0]), 3: [1.0]}
        with pytest.raises(sy.ValidationError, match="for the time of a write"):
            adapter.adapt(data)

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
    @pytest.mark.parametrize("time_of", [None, 7])
    def test_datetime_index(
        self, index: pd.DatetimeIndex, strict: bool, time_of: int | None
    ) -> None:
        """Should send the DatetimeIndex of a DataFrame as the time, in nanoseconds
        since the epoch in UTC, also when the writer opened with time_of."""
        adapter = _writer(
            ["d3"], [_stored(3), _stored(7)], clocks=[1], strict=strict, time_of=time_of
        )
        frame = adapter.adapt(pd.DataFrame({"d3": [1.0, 2.0]}, index=index))
        assert _columns(frame) == {3: [1.0, 2.0], 1: [5000, 6000]}
        adapter.codec.encode(frame)

    def test_datetime_index_beside_a_time_column(self) -> None:
        """Should send the time column of a DataFrame, not its DatetimeIndex."""
        adapter = _writer(["d3"], [_stored(3)], clocks=[1])
        df = pd.DataFrame(
            {"time": [7, 8], "d3": [1.0, 2.0]}, index=pd.DatetimeIndex([5, 6])
        )
        assert _columns(adapter.adapt(df)) == {1: [7, 8], 3: [1.0, 2.0]}

    def test_datetime_index_with_blank(self) -> None:
        """Should refuse a DatetimeIndex that holds a blank, and ignore one that is the
        time of no channel in the DataFrame."""
        adapter = _writer(["d3", "v4"], [_stored(3), _virtual(4)], clocks=[1])
        blank = pd.DatetimeIndex([pd.NaT])
        with pytest.raises(ValueError, match="'index' has missing values"):
            adapter.adapt(pd.DataFrame({"d3": [1.0]}, index=blank))
        frame = adapter.adapt(pd.DataFrame({"v4": [1.0]}, index=blank))
        assert _columns(frame) == {4: [1.0]}

    @pytest.mark.parametrize(
        ("channels", "groups"), [(["time", 3], None), ([3], [["time", 3]])]
    )
    def test_open_names_time(self, channels: list[Any], groups: Any) -> None:
        """Should refuse an open list or a time group that names "time", and look up
        nothing."""
        core = ChannelUnaryClient([])
        with pytest.raises(
            sy.ValidationError,
            match=r'^"time" is not a channel\. Writes take time under "time", and '
            r"frame\.time\(channel\) gives a channel's time\. To write to a channel "
            r'named "time", use its key\.$',
        ):
            WriteFrameAdapter(retriever=Retriever(client=core)).update(
                channels, time_groups=groups
            )
        assert core.requests == []

    def test_channel_named_time(self) -> None:
        """Should write a channel named time by its key, and take "time" as the time,
        which needs no lookup in a write alone."""
        adapter = _writer([4], [_stored(4, "time")], clocks=[2])
        data: Any = {"time": [5], 4: [1.0]}
        assert _columns(adapter.adapt(data)) == {2: [5], 4: [1.0]}
        other = _writer([3], [_stored(3)], clocks=[1])
        written: Any = {"time": [5], 3: [1.0]}
        assert other.is_cached(written, is_write=True)
        assert not other.is_cached({"time": 5})


def _series_in(unit: str, target_unit: str | None = None) -> sy.Series:
    return sy.Series([2.5], unit=unit, target_unit=target_unit)


_P1 = _virtual(1, "p1", unit="psi")
_BARE = _virtual(2, "bare")
_V1 = _virtual(3, "v1", unit="V")
_KPA = _series_in("kPa")


class TestUnitOfWrite:
    @pytest.mark.parametrize(
        ("data", "series"),
        [
            ("p1", _KPA),
            (["p1"], [_KPA]),
            ({"p1": _KPA}, None),
            ({"p1": sy.MultiSeries([_KPA, _KPA])}, None),
            (sy.Frame([1], [_KPA]), None),
            (sy.Frame(["p1"], [_KPA]), None),
        ],
    )
    def test_another_unit(self, data: Any, series: Any) -> None:
        """Should refuse samples in another unit than their channel, and take them when
        the writer names the unit."""
        with pytest.raises(
            sy.ValidationError,
            match=r"^the samples are in kPa and channel p1 is in psi: "
            r'pass unit="kPa"$',
        ):
            _writer([1], [_P1]).adapt(data, series)
        frame = _writer([1], [_P1], unit="kPa").adapt(data, series)
        assert next(iter(frame.series[0])) == 2.5

    def test_another_unit_beside_other_channels(self) -> None:
        """Should name the channel to give a unit when the writer holds several."""
        data: Any = {"p1": _KPA, "v1": _series_in("V")}
        with pytest.raises(sy.ValidationError, match=r'pass unit=\{"p1": "kPa"\}$'):
            _writer(["p1", "v1"], [_P1, _V1]).adapt(data)

    @pytest.mark.parametrize(("ch", "unit"), [(_P1, None), (_BARE, None), (_P1, "V")])
    def test_two_units(self, ch: Payload, unit: str | None) -> None:
        """Should refuse samples of one channel in two units, also when the channel has
        no unit or the writer names one."""
        adapter = _writer([ch.key], [ch], unit=unit)
        mixed = [_series_in("V"), _series_in("psi")]
        written: list[Any] = [
            {ch.key: sy.MultiSeries(mixed)},
            sy.Frame([ch.key, ch.key], mixed),
        ]
        for data in written:
            with pytest.raises(sy.ValidationError, match=r"in several units: V, psi$"):
                adapter.adapt(data)

    @pytest.mark.parametrize(
        ("ch", "data"),
        [
            (_P1, _series_in("psi")),
            (_P1, [2.5]),
            (_BARE, _KPA),
            # A read asked for psi, and the samples did not convert.
            (_V1, sy.MultiSeries([_series_in("V", "psi"), _series_in("V", "psi")])),
        ],
    )
    def test_write(self, ch: Payload, data: Any) -> None:
        """Should write samples in the unit of their channel, and samples when they or
        their channel have no unit."""
        frame = _writer([ch.key], [ch]).adapt(ch.key, data)
        assert next(iter(frame.series[0])) == 2.5


class TestChannelsOfWrite:
    @pytest.mark.parametrize(
        ("data", "want"),
        [
            ({"time": [5], "a": [1.0]}, ["a"]),
            (["a", "time"], ["a"]),
            (pd.DataFrame({"time": [5], "a": [1.0]}), ["a"]),
            (_frame({"time": [5], 3: [1.0]}), [3]),
            ("a", ["a"]),
            ([], []),
            ({"1048576": [1]}, [1048576]),
            (pd.DataFrame({"1048576": [1]}), [1048576]),
            ({"1048575": [1], "2024": [1]}, ["1048575", "2024"]),
            ({"0": [1]}, [0]),
            ({"4294967296": [1]}, ["4294967296"]),
            (["65539"], ["65539"]),
            ("65539", ["65539"]),
        ],
    )
    def test_channels(self, data: Any, want: list[Any]) -> None:
        """Should open a one-call write on its channels without the time: on a key for
        a record label of digits that can be a key, and on a path for any other
        string."""
        assert channels_of_write(data) == want

    @pytest.mark.parametrize("data", ["time", ["time"], {"time": [5]}])
    def test_time_alone(self, data: Any) -> None:
        """Should refuse a one-call write that holds only the time."""
        with pytest.raises(sy.ValidationError, match="use its key"):
            channels_of_write(data)


_A = _virtual(1, "a", sy.DataType.FLOAT64)
_B = _virtual(2, "b", sy.DataType.INT64)
_C = _virtual(3, "c", sy.DataType.FLOAT32)


class TestReadFrameAdapter:
    @pytest.mark.parametrize(
        ("lookups", "columns", "want"),
        [
            pytest.param([1, 2], [1, 2], [1, 2], id="keys"),
            pytest.param(["a", "b"], [1, 2], ["a", "b"], id="names"),
            pytest.param([3, 1, 2], [1, 2, 3], [3, 1, 2], id="keys, sorted"),
            pytest.param(["c", "a", "b"], [1, 2, 3], ["c", "a", "b"], id="sorted"),
            pytest.param([1, 2, 1], [2, 1], [1, 2], id="a key twice"),
            pytest.param(["a", "b", "a"], [2, 1], ["a", "b"], id="a name twice"),
            pytest.param([2, 1, "b"], [1, 2], ["b", 1], id="a key, then its name"),
            pytest.param(["a", "b"], [1, "b"], ["a", "b"], id="a column with a name"),
            pytest.param(["a", "c"], [1, 2, 3], ["a", "c"], id="a channel not read"),
            pytest.param(["a", "b"], [3], [], id="only a channel not read"),
            pytest.param(["a", "b"], [], [], id="an empty frame"),
            pytest.param([1], [1, 1], [1, 1], id="two series of a channel"),
        ],
    )
    def test_adapt(
        self, lookups: list[int | str], columns: list[Any], want: list[int | str]
    ) -> None:
        """Should keep the series of the channels read, in the order asked, each under
        the last lookup that names its channel."""
        channels: dict[int | str, Payload] = {}
        for ch in (_A, _B, _C):
            channels[ch.key] = channels[ch.name] = ch
        frame = sy.Frame(
            columns,
            [
                sy.Series([i], data_type=channels[c].data_type)
                for i, c in enumerate(columns)
            ],
        )
        held = [(channels[c].key, s) for c, s in frame.items()]
        reader = _reader(lookups, [_A, _B, _C])
        assert reader.keys == list(dict.fromkeys(channels[r].key for r in lookups))
        adapted = reader.adapt(frame)
        assert adapted.channels == want
        taken = [channels[c].key for c in want]
        assert [id(s) for s in adapted.series] == [
            id(s) for k in dict.fromkeys(taken) for key, s in held if key == k
        ]
        assert list(adapted.to_df().columns) == [
            channels[c].name for c in dict.fromkeys(want)
        ]

    def test_no_update(self) -> None:
        """Should read no channel before the first update."""
        assert ReadFrameAdapter(Retriever(client=ChannelUnaryClient([_A]))).keys == []

    def test_second_update(self) -> None:
        """Should read only the channels of the last update, as its codec does, which
        stays the codec that the stream holds."""
        reader = _reader(["a", "b"], [_A, _B, _C])
        writer = _writer(["a", "b"], [_A, _B, _C])
        codec = reader.codec
        reader.update([_C.key])
        writer.update([_C.key])
        assert reader.codec is codec
        assert reader.keys == [_C.key]
        sent = writer.codec.encode(writer.adapt({_C.key: [1.5, 2.5]}))
        frame = reader.adapt(sy.Frame(reader.codec.decode(sent)))
        assert _columns(frame) == {_C.key: [1.5, 2.5]}
        assert reader.adapt(_frame({1: [1.0], 2: [2]})).channels == []

    def test_update_of_a_missing_channel(self) -> None:
        """Should fail an update that names no channel."""
        with pytest.raises(sy.NotFoundError, match="missing does not exist"):
            _reader(["missing"], [_A])

    def test_time(self) -> None:
        """Should hold the time of each clock beside the channels of the frame, also
        when the frame holds no samples of the clock, since they can be in an earlier
        frame."""
        reader = _reader([3], [_C])
        frame = sy.Frame(
            [3, 3, 1, 2],
            [
                sy.Series([1.0], clock=1),
                sy.Series([2.0], clock=2),
                sy.Series([5], data_type=sy.DataType.TIMESTAMP, clock=1),
                sy.Series([6], data_type=sy.DataType.TIMESTAMP, clock=2),
            ],
        )
        read = reader.adapt(frame)
        assert read.channels == [3, 3]
        assert 1 not in read
        assert list(read.time("c")) == [5, 6]
        later = sy.Series([7], data_type=sy.DataType.TIMESTAMP, clock=2)
        read = reader.adapt(sy.Frame([2], [later]))
        assert read.channels == []
        assert list(read.time(sy.Series([3.0], clock=2))) == [7]

    def test_min_max(self) -> None:
        """Should index the least and the greatest samples by position, since they are
        not at the stamps of their group, also in an appended and a copied frame."""
        reader = _reader(
            [3], [_C], sy.LimitReduction(aggregation="min_max", point_limit=4)
        )
        times = sy.Series([5, 8], data_type=sy.DataType.TIMESTAMP, clock=1)
        read = reader.adapt(sy.Frame([3, 1], [sy.Series([1.0, 9.0], clock=1), times]))
        total = sy.Frame()
        total.append(read)
        for frame in (read, sy.Frame(read), total):
            df = frame.to_df()
            assert isinstance(df.index, pd.RangeIndex)
            assert df["c"].tolist() == [1.0, 9.0]
            assert list(frame.time(3)) == [5, 8]
