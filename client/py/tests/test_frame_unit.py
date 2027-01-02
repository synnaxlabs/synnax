#  Copyright 2027 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable
from pathlib import Path
from typing import Any

import pytest

import synnax as sy
from synnax.channel.payload import Payload, UnitSelection
from synnax.channel.retrieve import Retriever
from synnax.framer.adapter import ReadFrameAdapter
from synnax.framer.unit import UnitParams, units_of_write
from tests.framer import ChannelUnaryClient
from x.strings import random_name

pytestmark = pytest.mark.framer

_KEYS = 1 << 20
# The time that a read of a live stream waits for a frame.
_TIMEOUT = 5 * sy.TimeSpan.SECOND


def _channel(
    n: int,
    units: dict[int, str] | None = None,
    *,
    unit_key: int = 0,
    name: str = "",
    data_type: sy.DataType = sy.DataType.FLOAT64,
) -> Payload:
    """Returns the n-th channel, which has units and takes samples in unit_key."""
    return Payload(
        key=_KEYS + n,
        name=name or f"ch{n}",
        data_type=data_type,
        units=units,
        unit=(units or {}).get(unit_key, ""),
        unit_key=unit_key,
    )


def _open(
    channels: list[Payload],
    unit: UnitParams | None = None,
    client: ChannelUnaryClient | None = None,
) -> ReadFrameAdapter:
    """Returns an adapter open on channels, by key."""
    adapter = ReadFrameAdapter(
        Retriever(client=client or ChannelUnaryClient(channels)),
    )
    adapter.open([ch.key for ch in channels], unit)
    return adapter


def _units(
    adapter: ReadFrameAdapter,
    ch: Payload,
    *unit_keys: int,
    data_type: sy.DataType = sy.DataType.FLOAT64,
) -> list[tuple[str, str | None]]:
    """Returns the unit and the target unit of a series in each of unit_keys."""
    fr = adapter.adapt(
        sy.Frame(
            [ch.key] * len(unit_keys),
            [
                sy.Series([1], data_type=data_type, unit_key=unit_key)
                for unit_key in unit_keys
            ],
        )
    )
    return [(s.unit, s.target_unit) for s in fr.series]


def _at(second: int) -> sy.Timestamp:
    return sy.Timestamp(second * sy.TimeSpan.SECOND)


class TestReadUnits:
    @pytest.mark.parametrize(
        ("unit", "want"),
        [
            pytest.param(None, UnitSelection(keys={_KEYS: 1}), id="its own"),
            pytest.param("PSI", UnitSelection(texts={_KEYS: "PSI", _KEYS + 1: "PSI"})),
            pytest.param(" stored ", UnitSelection(stored=True), id="stored"),
            pytest.param(
                {_KEYS + 1: "V"},
                UnitSelection(texts={_KEYS + 1: "V"}, keys={_KEYS: 1}),
                id="by key",
            ),
            pytest.param(
                {"ch1": "V"},
                UnitSelection(texts={_KEYS + 1: "V"}, keys={_KEYS: 1}),
                id="by name",
            ),
            pytest.param(
                {str(_KEYS + 1): "V"},
                UnitSelection(texts={_KEYS + 1: "V"}, keys={_KEYS: 1}),
                id="by a key as text",
            ),
        ],
    )
    def test_take(self, unit: UnitParams | None, want: UnitSelection) -> None:
        """Should name the unit of each channel that has one or that the reader
        names one for."""
        adapter = _open(
            [_channel(0, {0: "psi", 1: "bar"}, unit_key=1), _channel(1)], unit
        )
        assert adapter.take_units() == want

    def test_take_no_units(self) -> None:
        """Should name nothing for channels with no units."""
        assert _open([_channel(0)]).take_units() is None

    def test_take_after_an_update(self) -> None:
        """Should name only the unit of the channels that no request named."""
        a, b = _channel(0, {0: "psi"}), _channel(1, {0: "V"})
        adapter = _open([a], client=ChannelUnaryClient([a, b]))
        assert adapter.take_units() == UnitSelection(keys={a.key: 0})
        adapter.update([a.key, b.key])
        assert adapter.take_units() == UnitSelection(keys={b.key: 0})
        adapter.update([b.key])
        assert adapter.take_units() is None

    def test_name_before_digits(self) -> None:
        """Should read a label as the name of a channel of the reader first."""
        ch = _channel(0, name=str(_KEYS + 5))
        adapter = ReadFrameAdapter(Retriever(client=ChannelUnaryClient([ch])))
        adapter.open([ch.name], {ch.name: "psi"})
        assert adapter.take_units() == UnitSelection(texts={ch.key: "psi"})

    @pytest.mark.parametrize(
        ("unit", "error", "match"),
        [
            (" ", sy.ValidationError, "a unit cannot be empty"),
            ({"ch0": ""}, sy.ValidationError, "a unit cannot be empty"),
            ({"nope": "psi"}, sy.NotFoundError, "nope"),
            (
                {"ch1": "psi"},
                sy.ValidationError,
                "cannot use a unit for channel ch1, which is not in the list",
            ),
            (
                {"ch0": "stored"},
                sy.ValidationError,
                'cannot use the unit "stored" for channel ch0 alone',
            ),
        ],
    )
    def test_refuse(self, unit: Any, error: type[Exception], match: str) -> None:
        """Should refuse a unit that the read cannot use."""
        client = ChannelUnaryClient([_channel(0), _channel(1)])
        with pytest.raises(error, match=match):
            _open([_channel(0)], unit, client)

    def test_label_in_the_unit_of_the_channel(self) -> None:
        """Should mark only the samples that did not convert."""
        ch = _channel(0, {0: "psi", 1: "bar", 2: "V"}, unit_key=1)
        assert _units(_open([ch]), ch, 0, 1, 2, 65_535) == [
            ("psi", "bar"),
            ("bar", None),
            ("V", "bar"),
            ("", None),
        ]

    def test_label_in_a_named_unit(self) -> None:
        """Should compare samples with the unit that the Core read the text as."""
        ch = _channel(0, {0: "psi", 1: "V"})
        adapter = _open([ch], "PSI")
        assert _units(adapter, ch, 0, 1) == [("psi", None), ("V", None)]
        adapter.fix_units(UnitSelection(keys={ch.key: 0}))
        assert _units(adapter, ch, 0, 1) == [("psi", None), ("V", "psi")]

    def test_label_in_a_unit_that_the_channel_never_had(self) -> None:
        """Should give converted samples the text that the Core answered."""
        ch = _channel(0, {0: "psi", 1: "V"})
        adapter = _open([ch], "BAR")
        adapter.fix_units(UnitSelection(texts={ch.key: "bar"}))
        assert _units(adapter, ch, 65_534, 1) == [("bar", None), ("V", "bar")]

    def test_label_stored_samples(self) -> None:
        """Should mark no sample of a read of the stored numbers."""
        ch = _channel(0, {0: "psi", 1: "V"})
        assert _units(_open([ch], "stored"), ch, 0, 1) == [("psi", None), ("V", None)]

    def test_label_with_no_unit(self) -> None:
        """Should mark no sample when the reader or the samples have no unit."""
        ch = _channel(0, {0: "", 1: "psi"})
        assert _units(_open([ch]), ch, 0, 1) == [("", None), ("psi", None)]
        ch = _channel(0, {0: "", 1: "psi"}, unit_key=1)
        assert _units(_open([ch]), ch, 0, 1) == [("", None), ("psi", None)]

    def test_label_no_numbers(self) -> None:
        """Should give no unit to samples that hold no numbers."""
        ch = _channel(0, {0: "psi"})
        for data_type in (sy.DataType.TIMESTAMP, sy.DataType.BOOLEAN):
            assert _units(_open([ch]), ch, 0, data_type=data_type) == [("", None)]

    def test_learn(self) -> None:
        """Should look up a unit that a writer added after the open, once."""
        ch = _channel(0, {0: "psi"})
        client = ChannelUnaryClient([ch])
        adapter = _open([ch], client=client)
        client.replace([_channel(0, {0: "bar", 1: "V"})])
        client.requests.clear()
        # A label that changed since does not change the unit of the reader.
        assert _units(adapter, ch, 0, 1) == [("psi", None), ("V", "psi")]
        assert _units(adapter, ch, 1, 1) == [("V", "psi")] * 2
        assert len(client.requests) == 1

    def test_learn_many(self) -> None:
        """Should look up the new units of every channel of a frame in one request, and
        ask once for one that was deleted since."""
        channels = [_channel(n) for n in range(3)]
        client = ChannelUnaryClient(channels)
        adapter = _open(channels, client=client)
        client.replace([_channel(n, {0: "", 1: "psi"}) for n in range(2)])
        client.requests.clear()
        keys = [ch.key for ch in channels]
        for _ in range(2):
            series = [sy.Series([1.0], unit_key=1) for _ in keys]
            fr = adapter.adapt(sy.Frame(keys, series))
            assert [s.unit for s in fr.series] == ["psi", "psi", ""]
        assert client.requests == [keys]


class TestUnitsOfWrite:
    def test_one_unit(self) -> None:
        """Should leave out the channels that hold no numbers."""
        channels = [
            _channel(0),
            _channel(1, data_type=sy.DataType.STRING),
            _channel(2, data_type=sy.DataType.TIMESTAMP),
            _channel(3, data_type=sy.DataType.INT8),
        ]
        keys = [ch.key for ch in channels]
        retriever = Retriever(client=ChannelUnaryClient(channels))
        assert units_of_write("psi", keys, channels, retriever) == {
            _KEYS: "psi",
            _KEYS + 3: "psi",
        }
        assert units_of_write({"ch1": "psi"}, keys, channels, retriever) == {
            _KEYS + 1: "psi"
        }
        assert units_of_write(None, keys, channels, retriever) == {}

    def test_refuse_stored(self) -> None:
        """Should refuse to write in the unit of stored samples."""
        ch = _channel(0)
        with pytest.raises(sy.ValidationError, match="cannot write samples in the"):
            units_of_write(
                "stored", [ch.key], [ch], Retriever(client=ChannelUnaryClient([ch]))
            )


class TestUnit:
    @pytest.fixture
    def pressure(self, client: sy.Synnax) -> sy.Channel:
        """A channel in psi that holds 10 psi at 1 s and 1 bar at 2 s."""
        ch = client.channels.create(
            name=f"pressure_{random_name()}", data_type="float64", unit="psi"
        )
        client.write(_at(1), ch.key, [10.0], time=[_at(1)])
        client.write(_at(2), ch.key, [1.0], time=[_at(2)], unit={ch.key: "Bar"})
        return ch

    def test_read(self, client: sy.Synnax, pressure: sy.Channel) -> None:
        """Should give every sample in the unit of the channel, or in the one named."""
        data = client.read(sy.TimeRange.MAX, pressure.key)
        assert data.unit == "psi"
        assert data.to_numpy() == pytest.approx([10, 14.503774])
        data = client.read(sy.TimeRange.MAX, pressure.key, unit="BAR")
        assert data.unit == "bar"
        assert data.to_numpy() == pytest.approx([0.6894757, 1])
        frame = client.read(
            sy.TimeRange.MAX, [pressure.name], unit={pressure.name: "KPA"}
        )
        assert frame[pressure.name].unit == "kPa"
        assert frame.to_df()[pressure.name].to_list() == pytest.approx([68.94757, 100])
        latest = client.read_latest(pressure.key, unit="bar")
        assert latest.to_numpy() == pytest.approx([1])

    def test_copy(self, client: sy.Synnax, pressure: sy.Channel) -> None:
        """Should refuse a copy in another unit until the script names it."""
        data = client.read(sy.TimeRange(_at(1), _at(2)), pressure.key, unit="kPa")
        copy = client.channels.create(
            name=f"copy_{random_name()}", data_type="float64", unit="psi"
        )
        with pytest.raises(sy.ValidationError, match=r'pass unit="kPa"$'):
            client.write(_at(1), copy.key, data, time=[_at(1)])
        client.write(_at(1), copy.key, data, time=[_at(1)], unit="kPa")
        copied = client.read(sy.TimeRange.MAX, copy.key)
        assert copied.to_numpy() == pytest.approx([10])

    @pytest.mark.parametrize(
        "write",
        [
            lambda ch, _: ch.write(_at(3), [1.0], time=[_at(3)], unit="bar"),
            lambda ch, rng: rng.write(ch.key, [1.0], time=[_at(3)], unit="bar"),
            lambda ch, rng: rng.write({"time": [_at(3)], ch.key: [1.0]}, unit="bar"),
        ],
        ids=["channel", "range", "range by key"],
    )
    def test_write_on_a_channel_or_range(
        self,
        client: sy.Synnax,
        pressure: sy.Channel,
        write: Callable[[sy.Channel, sy.Range], None],
    ) -> None:
        """Should take samples in the unit that a write on a channel or range names."""
        rng = client.ranges.create(
            name=random_name(), time_range=sy.TimeRange(_at(3), _at(4))
        )
        write(pressure, rng)
        data = client.read(rng.time_range, pressure.key)
        assert data.to_numpy() == pytest.approx([14.503774])

    def test_read_stored(self, client: sy.Synnax, pressure: sy.Channel) -> None:
        """Should give the numbers as recorded, one series for each unit."""
        data = client.read(sy.TimeRange.MAX, pressure.key, unit="stored")
        assert [(s.unit, s.target_unit, list(s)) for s in data.series] == [
            ("psi", None, [10]),
            ("bar", None, [1]),
        ]
        with pytest.raises(ValueError, match="cannot read samples in"):
            data.to_numpy()

    def test_read_samples_that_do_not_convert(
        self, client: sy.Synnax, pressure: sy.Channel, tmp_path: Path
    ) -> None:
        """Should refuse one array of samples that did not convert."""
        data = client.read(sy.TimeRange.MAX, pressure.key, unit="v")
        assert [(s.unit, s.target_unit) for s in data.series] == [
            ("psi", "V"),
            ("bar", "V"),
        ]
        with pytest.raises(ValueError, match="cannot read samples in psi and in V"):
            data.to_numpy()
        frame = client.read(sy.TimeRange.MAX, [pressure.key], unit="V")
        with pytest.raises(ValueError, match="cannot read samples in"):
            frame.to_df()
        with pytest.raises(sy.ValidationError, match="shorten the time range"):
            client.read_csv(
                sy.TimeRange.MAX, pressure.key, dest=tmp_path / "v.csv", unit="V"
            )

    def test_read_csv(
        self, client: sy.Synnax, pressure: sy.Channel, tmp_path: Path
    ) -> None:
        """Should write the samples in the unit named."""
        dest = tmp_path / "pressure.csv"
        client.read_csv(
            sy.TimeRange(_at(1), _at(2)), pressure.key, dest=dest, unit="Pa"
        )
        value = dest.read_text().splitlines()[1].split(",")[1]
        assert float(value) == pytest.approx(68947.57)

    def test_iterate(self, client: sy.Synnax, pressure: sy.Channel) -> None:
        """Should iterate in the unit named."""
        with client.open_iterator(sy.TimeRange.MAX, pressure.key, unit="KPA") as i:
            series = [s for fr in i for s in fr[pressure.key].series]
        assert {(s.unit, s.target_unit) for s in series} == {("kPa", None)}
        assert [v for s in series for v in s] == pytest.approx([68.94757, 100])

    @pytest.mark.asyncio
    async def test_iterate_async(self, client: sy.Synnax, pressure: sy.Channel) -> None:
        """Should mark the samples that do not convert to the unit named."""
        i = await client.open_async_iterator(sy.TimeRange.MAX, pressure.key, unit="v")
        try:
            series = [s async for fr in i for s in fr[pressure.key].series]
        finally:
            await i.close()
        assert [(s.unit, s.target_unit) for s in series] == [("psi", "V"), ("bar", "V")]

    def test_stream(self, client: sy.Synnax, pressure: sy.Channel) -> None:
        """Should stream in the unit that each channel has at the open, or that the
        reader named, also after an update."""
        other = client.channels.create(
            name=f"other_{random_name()}", data_type="float64", unit="psi"
        )
        names = [pressure.name, other.name]
        with (
            client.open_streamer(pressure.key, unit="Bar") as named,
            client.open_streamer(pressure.key) as plain,
            client.open_writer(_at(3), names, unit="kPa") as w,
        ):
            w.write({"time": [_at(3)], pressure.name: [100], other.name: [200]})
            for s, unit, value in ((named, "bar", 1), (plain, "psi", 14.503774)):
                fr = s.read(timeout=_TIMEOUT)
                assert fr is not None
                assert fr[pressure.key].unit == unit
                assert fr[pressure.key].to_numpy() == pytest.approx([value])
            named.update([pressure.key, other.key])
            # Frames of before the update hold only the first channel.
            added = sy.MultiSeries([])
            for i in range(4, 200):
                w.write({"time": [_at(i)], pressure.name: [100], other.name: [200]})
                fr = named.read(timeout=_TIMEOUT)
                assert fr is not None
                if other.key in fr:
                    added = fr[other.key]
                    break
            assert added.unit == "bar"
            assert added.to_numpy() == pytest.approx([2])

    @pytest.mark.asyncio
    async def test_stream_a_new_unit(
        self, client: sy.Synnax, pressure: sy.Channel
    ) -> None:
        """Should name a unit that a writer adds while the stream is open."""
        s = await client.open_async_streamer(pressure.key)
        w = await client.open_async_writer(_at(3), pressure.key, unit="V")
        try:
            await w.write({"time": [_at(3)], pressure.name: [5]})
            fr = await s.read(timeout=_TIMEOUT)
        finally:
            await w.close()
            await s.close()
        assert fr is not None
        series = fr[pressure.key].series[0]
        assert (series.unit, series.target_unit, list(series)) == ("V", "psi", [5])
