#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Callable, Mapping, Sequence
from typing import NamedTuple

import numpy as np
import pytest

import synnax as sy
from tests.channel import create_stored
from x.strings import random_name
from x.telem import CrudeSeries, seconds_linspace
from x.testutil import assert_eventually

# Seconds to wait for a written sample to come back through the calculation pipeline.
READ_TIMEOUT = 5


def _create_calculated(
    client: sy.Synnax,
    expression: str,
    *operations: sy.calculation.Operation,
) -> sy.Channel:
    """Creates a calculation and returns the channel that it writes."""
    calc = client.calculations.create(
        name=random_name(), expression=expression, operations=list(operations)
    )
    return client.channels.retrieve(calc.output)


def _write_domain(
    client: sy.Synnax, start: int, data: dict[sy.Channel, list[float]]
) -> None:
    """Writes one domain with a writer of its own. The samples sit one second apart,
    from start seconds after the epoch. A writer that starts within 1.5 steps of the
    last stamp of its channel continues the domain."""
    count = len(next(iter(data.values())))
    with client.open_writer(
        start * sy.TimeSpan.SECOND, [ch.key for ch in data], enable_auto_commit=True
    ) as w:
        frame: dict[int | str, CrudeSeries] = {ch.key: v for ch, v in data.items()}
        w.write({"time": seconds_linspace(start, count=count), **frame})


def _ranks(multi: sy.MultiSeries) -> list[int]:
    """Returns the rank of the domain of each series among the domains of multi. The
    Core numbers domains across every channel, so specs compare ranks, not numbers."""
    domains = [series.alignment.domain_index for series in multi.series]
    return [sorted(set(domains)).index(d) for d in domains]


def _assert_domains(
    res: sy.Frame, ch: sy.Channel, domains: Mapping[int, np.ndarray | Sequence[float]]
) -> sy.MultiSeries:
    """Checks that a read holds one series of ch for each domain, with the values and
    the time of the domain. domains gives the values that start at each second. Returns
    the series of ch."""
    multi = res[ch.key]
    assert len(multi.series) == len(domains)
    for series, time, (start, values) in zip(
        multi.series, res.time(ch.key).series, domains.items(), strict=True
    ):
        assert series.alignment == time.alignment
        np.testing.assert_array_equal(series, values)
        stamps = seconds_linspace(start, count=len(values))
        assert [int(t) for t in time.to_numpy()] == [int(t) for t in stamps]
    return multi


# The samples of each channel of a chain, by its name in the chain.
_Samples = dict[str, np.ndarray]
# The calculations of a chain in order: the expression of each, which names the channels
# before it in braces, and the same calculation in Python.
_Steps = dict[str, tuple[str, Callable[[_Samples], np.ndarray]]]


class _Chain:
    """Source channels, and calculations that build on them and on each other."""

    def __init__(self, client: sy.Synnax, sources: list[str], steps: _Steps) -> None:
        self.client = client
        self.steps = steps
        self.channels = {n: create_stored(client, sy.DataType.FLOAT32) for n in sources}
        for name, (expression, _) in steps.items():
            names = {n: ch.handle for n, ch in self.channels.items()}
            self.channels[name] = _create_calculated(client, expression.format(**names))
        self.keys = [self.channels[name].key for name in steps]

    def write(self, start: int, **sources: list[float]) -> None:
        """Writes one domain of the sources from start seconds after the epoch."""
        _write_domain(
            self.client, start, {self.channels[n]: v for n, v in sources.items()}
        )

    def expected(self, **sources: list[float]) -> _Samples:
        """Returns the samples of each calculation for the samples of the sources."""
        samples = {n: np.array(v, dtype=np.float32) for n, v in sources.items()}
        for name, (_, calculate) in self.steps.items():
            samples[name] = calculate(samples)
        return {name: samples[name] for name in self.steps}

    def expect_streamed(self, streamer: sy.Streamer, **sources: list[float]) -> None:
        """Reads frames until each calculation has a sample for each source sample, and
        checks them."""
        count = len(next(iter(sources.values())))
        got: dict[int, list[float]] = {key: [] for key in self.keys}
        while any(len(samples) < count for samples in got.values()):
            frame = streamer.read(timeout=READ_TIMEOUT)
            assert frame is not None
            for key, series in frame.items():
                got[int(key)].extend(series.to_numpy())
        for name, samples in self.expected(**sources).items():
            np.testing.assert_allclose(
                got[self.channels[name].key], samples, rtol=1e-4, err_msg=name
            )


@pytest.mark.framer
@pytest.mark.calculations
class TestCalculatedChannelStreaming:
    def test_basic_calculated_channel_stream(self, client: sy.Synnax) -> None:
        src_channels = [create_stored(client, sy.DataType.FLOAT32) for _ in range(2)]
        calc_channel = _create_calculated(
            client, f"return {src_channels[0].handle} + {src_channels[1].handle}"
        )
        value = np.array([2.0], dtype=np.float32)
        with (
            client.open_streamer(calc_channel.key) as streamer,
            client.open_writer(
                sy.Timestamp.now(), [ch.key for ch in src_channels]
            ) as writer,
        ):

            def write_sources() -> None:
                a, b = src_channels
                writer.write(
                    {
                        "time": sy.Timestamp.now(),
                        a.key: value / 2,
                        b.key: value / 2,
                    }
                )

            # The calculation subscribes to its sources asynchronously, so writes made
            # before it is listening produce no frame at all.
            def await_first_calculation() -> None:
                write_sources()
                assert streamer.read(timeout=0.5) is not None

            assert_eventually(await_first_calculation)

            alignments = []
            for _ in range(5):
                write_sources()
                frame = streamer.read(timeout=READ_TIMEOUT)
                assert frame is not None
                assert frame.channels == [calc_channel.key]
                series = frame[calc_channel.key]
                assert np.array_equal(series, value)
                alignments.append(int(series.alignment))
            assert alignments[0] != 0
            assert alignments == list(range(alignments[0], alignments[0] + 5))

    def test_stream_timestamps_once_beside_calculation(self, client: sy.Synnax) -> None:
        """Should stream each sample of a timestamp channel once beside a calculation of
        it.
        """
        times = create_stored(client, sy.DataType.TIMESTAMP)
        calc = _create_calculated(client, f"return {times.handle}")
        start = sy.Timestamp.now()
        sent = [int(start + i * sy.TimeSpan.SECOND) for i in range(20)]
        received: dict[int, list[int]] = {times.key: [], calc.key: []}
        with (
            client.open_streamer([times.key, calc.key]) as streamer,
            client.open_writer(start, times.key) as writer,
        ):
            for stamp in sent:
                writer.write({"time": stamp, times.key: stamp})
            while received[calc.key][-1:] != sent[-1:]:
                frame = streamer.read(timeout=READ_TIMEOUT)
                assert frame is not None
                for key, samples in received.items():
                    if key in frame:
                        samples.extend(np.array(frame[key], dtype=np.int64).tolist())
        assert received == {times.key: sent, calc.key: sent}

    @pytest.mark.parametrize(
        "names",
        [
            pytest.param(["temp"], id="temp"),
            pytest.param(["temp", "calc"], id="temp and calc"),
            pytest.param(["calc"], id="calc"),
            pytest.param(["temp", "calc", "nested"], id="temp, calc, and nested"),
            pytest.param(["calc", "nested"], id="calc and nested"),
        ],
    )
    @pytest.mark.parametrize("throttle_rate", [0, 60])
    def test_stream_beside_input(
        self, client: sy.Synnax, names: list[str], throttle_rate: int
    ) -> None:
        """Should stream each sample once on each channel with its own time."""
        temp = create_stored(client, sy.DataType.FLOAT32)
        calc = _create_calculated(client, f"return {temp.handle} * 2")
        nested = _create_calculated(client, f"return {calc.handle} + 1")
        start = sy.Timestamp.now()
        stamps = [start + i * sy.TimeSpan.SECOND for i in range(100, 103)]
        channels = {"temp": temp, "calc": calc, "nested": nested}
        keys = [channels[name].key for name in names]
        # The first samples only show that the calculation listens, so the expected
        # samples are larger than each of them.
        samples: dict[str, list[float]] = {
            "temp": [100, 101, 102],
            "calc": [200, 202, 204],
            "nested": [201, 203, 205],
        }
        written_at: dict[int | str, Callable[[float], int]] = {
            temp.key: lambda v: int(start + int(v) * sy.TimeSpan.SECOND),
            calc.key: lambda v: int(start + int(v / 2) * sy.TimeSpan.SECOND),
            nested.key: lambda v: int(start + int((v - 1) / 2) * sy.TimeSpan.SECOND),
        }
        expected: dict[int | str, list[float]] = {
            channels[name].key: samples[name] for name in names
        }
        got: dict[int | str, list[float]] = {key: [] for key in keys}
        warm: set[int | str] = set()

        def collect(frame: sy.Frame) -> None:
            for key, series in frame.items():
                warm.add(key)
                assert [int(t) for t in frame.time(series).to_numpy()] == [
                    written_at[key](v) for v in series.to_numpy()
                ]
                got[key].extend(v for v in series.to_numpy() if v >= expected[key][0])

        with (
            client.open_streamer(keys, throttle_rate=throttle_rate) as streamer,
            client.open_writer(start, temp.key) as writer,
        ):
            written = 0
            while warm != set(keys):
                assert written < 99
                writer.write(
                    {
                        "time": start + written * sy.TimeSpan.SECOND,
                        temp.key: float(written),
                    }
                )
                written += 1
                if (frame := streamer.read(timeout=0.2)) is not None:
                    collect(frame)
            for value, stamp in enumerate(stamps, start=100):
                writer.write({"time": stamp, temp.key: float(value)})
            while any(len(got[key]) < 3 for key in keys):
                frame = streamer.read(timeout=READ_TIMEOUT)
                assert frame is not None
                collect(frame)
            while (frame := streamer.read(timeout=0.5)) is not None:
                collect(frame)
        assert got == expected

    @pytest.mark.parametrize("data_type", [sy.DataType.FLOAT32, sy.DataType.UINT8])
    def test_stream_passthrough_virtual_channel(
        self, client: sy.Synnax, data_type: sy.DataType
    ) -> None:
        virt = client.channels.create(
            name=random_name(), data_type=data_type, virtual=True
        )
        calc = _create_calculated(client, f"return {virt.handle} * 2")
        value = np.array([3], dtype=np.uint8)
        with (
            client.open_streamer(calc.key) as streamer,
            client.open_writer(sy.Timestamp.now(), [virt.key]) as writer,
        ):
            writer.write({virt.key: value})
            writer.commit()
            frame = streamer.read(timeout=2)
            assert frame is not None
            assert np.array_equal(frame[calc.key], value * 2)


@pytest.mark.framer
@pytest.mark.calculations
class TestCalculatedChannelRead:
    @pytest.mark.parametrize(
        "steps",
        [
            pytest.param(
                {
                    "double": ("return {a} * 2", lambda s: s["a"] * 2),
                    "square": ("return {a} * {a}", lambda s: s["a"] * s["a"]),
                    "plus": ("return {a} + 100", lambda s: s["a"] + 100),
                },
                id="three of one channel",
            ),
            pytest.param(
                {
                    "double": ("return {a} * 2", lambda s: s["a"] * 2),
                    "plus": ("return {double} + 5", lambda s: s["double"] + 5),
                    "triple": ("return {plus} * 3", lambda s: s["plus"] * 3),
                },
                id="nested",
            ),
            pytest.param(
                {
                    "above": (
                        "if ({a} > 5) {{\n    return 4\n}} else {{\n    return 5\n}}",
                        lambda s: np.where(s["a"] > 5, 4, 5),
                    )
                },
                id="conditional",
            ),
            pytest.param(
                {
                    "minus": ("return 1000 - {a}", lambda s: 1000 - s["a"]),
                    "divided": ("return 1000.0 / {a}", lambda s: 1000 / s["a"]),
                },
                id="literal on the left",
            ),
        ],
    )
    def test_read_across_domains(self, client: sy.Synnax, steps: _Steps) -> None:
        """Should read each calculation in the domains of its source, beside the others
        and alone."""
        chain = _Chain(client, ["a"], steps)
        domains = {1: [1.0, 2.0, 3.0, 4.0, 5.0], 7: [6.0, 7.0, 8.0], 1000: [10.0, 2.0]}
        for start, a in domains.items():
            chain.write(start, a=a)
        beside = client.read(sy.TimeRange.MAX, chain.keys)
        for name in steps:
            calc = chain.channels[name]
            expected = {
                start: chain.expected(a=a)[name] for start, a in domains.items()
            }
            alone = client.read(sy.TimeRange.MAX, [calc.key])
            assert alone.channels == [calc.key] * len(domains)
            for res in (beside, alone):
                multi = _assert_domains(res, calc, expected)
                assert _ranks(multi) == [0, 1, 2]
                assert [s.alignment.sample_index for s in multi.series] == [0, 0, 0]

    @pytest.mark.parametrize(
        "steps",
        [
            pytest.param(
                {
                    "sum": ("return {a} + {b}", lambda s: s["a"] + s["b"]),
                    "last": ("return {sum} * 2", lambda s: s["sum"] * 2),
                },
                id="two channels",
            ),
            pytest.param(
                {
                    "plus": ("return {a} + 10", lambda s: s["a"] + 10),
                    "times": ("return {a} * 5", lambda s: s["a"] * 5),
                    "last": (
                        "return {plus} + {times}",
                        lambda s: s["plus"] + s["times"],
                    ),
                },
                id="two calculations of one channel",
            ),
        ],
    )
    def test_read_two_inputs_across_domains(
        self, client: sy.Synnax, steps: _Steps
    ) -> None:
        """Should read each calculation beside the sources and alone."""
        chain = _Chain(client, ["a", "b"], steps)
        a_domains = {1: [1.0, 2.0, 3.0], 7: [6.0, 7.0, 8.0]}
        b_domains = {1: [-2.0, -3.0, -5.0], 7: [-3.0, -4.0, -7.0]}
        for start, a in a_domains.items():
            chain.write(start, a=a, b=b_domains[start])
        a_ch, b_ch = chain.channels["a"], chain.channels["b"]
        for name in steps:
            calc = chain.channels[name]
            expected = {
                start: chain.expected(a=a, b=b_domains[start])[name]
                for start, a in a_domains.items()
            }
            beside = client.read(sy.TimeRange.MAX, [a_ch.key, b_ch.key, calc.key])
            assert _ranks(_assert_domains(beside, a_ch, a_domains)) == [0, 1]
            assert _ranks(_assert_domains(beside, b_ch, b_domains)) == [0, 1]
            alone = client.read(sy.TimeRange.MAX, [calc.key])
            assert alone.channels == [calc.key] * len(expected)
            for res in (beside, alone):
                # A calculation of two inputs has a clock of its own, whose domains have
                # no order.
                assert sorted(_ranks(_assert_domains(res, calc, expected))) == [0, 1]

    def test_read_after_each_write(self, client: sy.Synnax) -> None:
        """Should read later and earlier domains that are written after a read."""
        src = create_stored(client, sy.DataType.FLOAT32)
        calc = _create_calculated(client, f"return {src.handle}")
        written: dict[int, list[float]] = {}
        for start, values in (
            (5, [10.0, 20.0, 30.0]),
            (9, [50.0, 60.0]),
            (1, [0.0, 5.0]),
        ):
            _write_domain(client, start, {src: values})
            written[start] = values
            res = client.read(sy.TimeRange.MAX, [calc.key])
            assert res.channels == [calc.key] * len(written)
            _assert_domains(res, calc, dict(sorted(written.items())))

    def test_read_to_df(self, client: sy.Synnax) -> None:
        """Should index the rows of a calculation by its time."""
        src = create_stored(client, sy.DataType.FLOAT32)
        calc = _create_calculated(client, f"return {src.handle} * 2")
        _write_domain(client, 5, {src: [1.0, 2.0, 3.0]})
        df = client.read(sy.TimeRange.MAX, [calc.name]).to_df()
        assert list(df.columns) == [calc.name]
        assert list(df[calc.name]) == [2.0, 4.0, 6.0]
        assert [ts.value for ts in df.index] == [
            int(ts) for ts in seconds_linspace(5, count=3)
        ]

    def test_read_after_source_is_deleted(self, client: sy.Synnax) -> None:
        """Should fail to read a calculated channel after its source is deleted."""
        src = create_stored(client, sy.DataType.FLOAT32)
        calc = _create_calculated(client, f"return {src.handle} * 2")
        _write_domain(client, 5, {src: [1.0, 2.0, 3.0]})
        assert len(client.read(sy.TimeRange.MAX, calc.key)) == 3
        client.channels.delete(src.key)
        with pytest.raises(Exception, match="undefined symbol"):
            client.read(sy.TimeRange.MAX, [calc.key])

    @pytest.mark.parametrize(
        ("expression", "match"),
        [
            ("return nonexistent_channel + 1", "undefined symbol"),
            # The literal accepts both types, so only the channels can disagree.
            ("return 1000.0 - {f32} + {f64}", "type mismatch"),
        ],
        ids=["unknown channel", "mixed types"],
    )
    def test_refuse_expression(
        self, client: sy.Synnax, expression: str, match: str
    ) -> None:
        """Should refuse to create a calculation that cannot compile."""
        names = {
            "f32": create_stored(client, sy.DataType.FLOAT32).handle,
            "f64": create_stored(client, sy.DataType.FLOAT64).handle,
        }
        with pytest.raises(Exception, match=match):
            _create_calculated(client, expression.format(**names))


class _Batch(NamedTuple):
    """One write, and the samples that the calculation gives for it."""

    # Seconds after the start of the writer.
    seconds: list[int]
    values: list[float]
    expected: list[float]
    # The seconds at which the reset channel is true.
    resets: tuple[int, ...] = ()


@pytest.mark.framer
@pytest.mark.calculations
class TestCalculationOperations:
    @pytest.mark.parametrize(
        ("operation", "batches"),
        [
            pytest.param(
                lambda _: sy.calculation.AvgOperation(),
                [
                    _Batch([1, 2, 3], [10, 20, 30], [20]),
                    _Batch([4, 5, 6], [40, 50, 60], [35]),
                ],
                id="avg",
            ),
            pytest.param(
                lambda _: sy.calculation.AvgOperation(duration=5 * sy.TimeSpan.SECOND),
                [
                    _Batch([1, 2, 3], [10, 20, 30], [20]),
                    _Batch([6, 7], [40, 50], [45]),
                    _Batch([11], [60], [60]),
                ],
                id="avg over a duration",
            ),
            pytest.param(
                lambda _: sy.calculation.MinOperation(duration=5 * sy.TimeSpan.SECOND),
                [
                    _Batch([1, 2, 3], [30, 10, 20], [10]),
                    _Batch([6, 7], [50, 40], [40]),
                ],
                id="min over a duration",
            ),
            pytest.param(
                lambda _: sy.calculation.MaxOperation(duration=5 * sy.TimeSpan.SECOND),
                [
                    _Batch([1, 2, 3], [10, 30, 20], [30]),
                    _Batch([6, 7], [15, 25], [25]),
                ],
                id="max over a duration",
            ),
            pytest.param(
                lambda reset: sy.calculation.AvgOperation(reset=reset),
                [
                    _Batch([1, 2, 3], [10, 20, 30], [20]),
                    _Batch([4, 5], [40, 50], [45], resets=(4,)),
                ],
                id="avg with a reset",
            ),
            pytest.param(
                lambda reset: sy.calculation.MinOperation(reset=reset),
                [
                    _Batch([1, 2, 3], [30, 10, 20], [10]),
                    _Batch([4, 5], [50, 40], [40], resets=(4,)),
                ],
                id="min with a reset",
            ),
            pytest.param(
                lambda reset: sy.calculation.MaxOperation(reset=reset),
                [
                    _Batch([1, 2, 3], [10, 30, 20], [30]),
                    _Batch([4, 5], [15, 25], [25], resets=(4,)),
                ],
                id="max with a reset",
            ),
            pytest.param(
                lambda reset: sy.calculation.AvgOperation(
                    duration=10 * sy.TimeSpan.SECOND, reset=reset
                ),
                [
                    _Batch([1, 2], [10, 20], [15]),
                    _Batch([3], [30], [30], resets=(3,)),
                    _Batch([4], [40], [35]),
                ],
                id="avg with a duration and a reset",
            ),
            pytest.param(
                lambda reset: sy.calculation.AvgOperation(reset=reset),
                [
                    _Batch([1, 2], [10, 20], [15]),
                    _Batch([3, 4, 5], [30, 40, 50], [50], resets=(3, 5)),
                ],
                id="avg with two resets in one write",
            ),
            pytest.param(
                lambda _: sy.calculation.DerivativeOperation(),
                [
                    _Batch([1, 2, 4], [10, 20, 40], [0, 10, 10]),
                    _Batch([6, 7], [0, -5], [-20, -5]),
                ],
                id="derivative",
            ),
        ],
    )
    def test_operation_over_batches(
        self,
        client: sy.Synnax,
        operation: Callable[[sy.channel.Key], sy.calculation.Operation],
        batches: list[_Batch],
    ) -> None:
        """Should carry the state of an operation from one write to the next."""
        data = create_stored(client, sy.DataType.FLOAT32)
        reset = create_stored(client, sy.DataType.BOOLEAN)
        calc = _create_calculated(client, f"return {data.handle}", operation(reset.key))
        # Each window starts at a multiple of its duration, so a start on a multiple of
        # 30 seconds puts the same samples in each window on every pass.
        now = int(sy.Timestamp.now())
        start = sy.Timestamp(now - now % int(30 * sy.TimeSpan.SECOND))
        with (
            client.open_streamer(calc.key) as streamer,
            client.open_writer(start, [data.key, reset.key]) as writer,
        ):
            written = 0
            domains = set()
            for batch in batches:
                writer.write(
                    {
                        "time": [start + s * sy.TimeSpan.SECOND for s in batch.seconds],
                        data.key: np.array(batch.values, dtype=np.float32),
                        reset.key: np.array([s in batch.resets for s in batch.seconds]),
                    }
                )
                frame = streamer.read(timeout=READ_TIMEOUT)
                assert frame is not None
                series = frame[calc.key]
                assert series.to_numpy().tolist() == pytest.approx(batch.expected)
                # An output has the time and the alignment of the last sample it folds.
                count = len(batch.expected)
                assert [int(t) for t in frame.time(calc.key).to_numpy()] == [
                    int(start + s * sy.TimeSpan.SECOND) for s in batch.seconds[-count:]
                ]
                written += len(batch.seconds)
                assert series.alignment.sample_index == written - count
                domains.add(series.alignment.domain_index)
            assert len(domains) == 1

    @pytest.mark.parametrize(
        "values", [[42.0], [5.0, 5.0, 5.0, 5.0]], ids=["one sample", "equal samples"]
    )
    def test_stream_operations_together(
        self, client: sy.Synnax, values: list[float]
    ) -> None:
        """Should give the one distinct value as the min, the max, and the average."""
        data = create_stored(client, sy.DataType.FLOAT32)
        calcs = [
            _create_calculated(client, f"return {data.handle}", operation)
            for operation in (
                sy.calculation.MinOperation(),
                sy.calculation.MaxOperation(),
                sy.calculation.AvgOperation(),
            )
        ]
        start = sy.Timestamp.now()
        stamps = [start + i * sy.TimeSpan.SECOND for i in range(len(values))]
        with (
            client.open_streamer([calc.key for calc in calcs]) as streamer,
            client.open_writer(start, data.key) as writer,
        ):
            writer.write({"time": stamps, data.key: values})
            frame = streamer.read(timeout=READ_TIMEOUT)
            assert frame is not None
            for calc in calcs:
                assert frame[calc.key].to_numpy().tolist() == values[:1]

    @pytest.mark.parametrize(
        ("operation", "one", "two", "expected"),
        [
            (sy.calculation.AvgOperation, [10, 20, 30], [40, 50, 60], (20, 35)),
            (sy.calculation.MinOperation, [30, 10, 20], [60, 40, 50], (10, 10)),
            (sy.calculation.MaxOperation, [10, 30, 20], [40, 60, 50], (30, 60)),
        ],
        ids=["avg", "min", "max"],
    )
    def test_read_operation_across_domains(
        self,
        client: sy.Synnax,
        operation: Callable[[], sy.calculation.Operation],
        one: list[float],
        two: list[float],
        expected: tuple[float, float],
    ) -> None:
        """Should give one sample for each domain, at the last sample it holds."""
        data = create_stored(client, sy.DataType.FLOAT32)
        calc = _create_calculated(client, f"return {data.handle}", operation())
        _write_domain(client, 1, {data: one})
        _write_domain(client, 6, {data: two})
        res = client.read(sy.TimeRange.MAX, [calc.key])
        multi = _assert_domains(res, calc, {3: [expected[0]], 8: [expected[1]]})
        assert _ranks(multi) == [0, 1]
        assert [s.alignment.sample_index for s in multi.series] == [2, 2]


@pytest.mark.framer
@pytest.mark.calculations
class TestDeepChain:
    def test_read_and_stream_while_writers_come_and_go(self, client: sy.Synnax) -> None:
        """Should give each calculation of two deep chains in reads and in streams, on
        two clocks, while writers and streamers open and close."""
        chain = _Chain(
            client,
            ["a", "b"],
            {
                "offset": ("return {a} + 10", lambda s: s["a"] + 10),
                "left": ("return 1000 - {a}", lambda s: 1000 - s["a"]),
                "scaled": ("return 2.5 * {a}", lambda s: 2.5 * s["a"]),
                "product": ("return {a} * {b}", lambda s: s["a"] * s["b"]),
                "power": ("return {a} ^ 2", lambda s: s["a"] ** 2),
                "celsius": (
                    "return ({a} - 32) * 5 / 9",
                    lambda s: (s["a"] - 32) * 5 / 9,
                ),
                "inverse": ("return 10000.0 / {a}", lambda s: 10000 / s["a"]),
                "tripled": ("return {offset} * 3", lambda s: s["offset"] * 3),
                "combined": (
                    "return {scaled} + {product}",
                    lambda s: s["scaled"] + s["product"],
                ),
                "third": (
                    "return {tripled} - {left}",
                    lambda s: s["tripled"] - s["left"],
                ),
                "fourth": (
                    "return ({third} + {inverse}) / 10",
                    lambda s: (s["third"] + s["inverse"]) / 10,
                ),
            },
        )
        other = _Chain(
            client,
            ["c"],
            {
                "line": ("return {c} * 3 + 7", lambda s: s["c"] * 3 + 7),
                "power": ("return {line} ^ 2", lambda s: s["line"] ** 2),
            },
        )
        written: dict[str, list[float]] = {"a": [], "b": [], "c": []}

        def write(start: int, a: list[float], b: list[float]) -> None:
            chain.write(start, a=a, b=b)
            written["a"] += a
            written["b"] += b

        def write_other(start: int, c: list[float]) -> None:
            other.write(start, c=c)
            written["c"] += c

        def expect_read() -> None:
            for one, sources in ((chain, ("a", "b")), (other, ("c",))):
                res = client.read(sy.TimeRange.MAX, one.keys)
                expected = one.expected(**{n: written[n] for n in sources})
                for name, samples in expected.items():
                    np.testing.assert_allclose(
                        res[one.channels[name].key], samples, rtol=1e-4, err_msg=name
                    )

        write(1, [10.0, 20.0, 50.0], [2.0, 4.0, 1.0])
        write_other(1, [5.0, 15.0])
        expect_read()
        write(10, [100.0, 5.0, 25.0, 40.0], [3.0, 5.0, 2.0, 3.0])
        write_other(10, [1.0, 100.0, 50.0, 8.0, 200.0])
        expect_read()

        # One streamer outlives several writers.
        with client.open_streamer(chain.keys) as streamer:
            for start, a, b in (
                (20, [8.0, 15.0], [4.0, 1.0]),
                (30, [200.0, 7.0, 33.0], [2.0, 8.0, 4.0]),
                (40, [42.0], [6.0]),
                (50, [99.0], [1.0]),
                (60, [3.0], [9.0]),
            ):
                write(start, a, b)
                chain.expect_streamed(streamer, a=a, b=b)

        # A new streamer starts at the samples that come after it.
        with (
            client.open_streamer(chain.keys) as streamer,
            client.open_streamer(other.keys) as other_streamer,
        ):
            write(70, [11.0], [3.0])
            chain.expect_streamed(streamer, a=[11.0], b=[3.0])
            write(71, [22.0], [6.0])
            chain.expect_streamed(streamer, a=[22.0], b=[6.0])
            write(80, [55.0], [5.0])
            write_other(80, [77.0])
            chain.expect_streamed(streamer, a=[55.0], b=[5.0])
            other.expect_streamed(other_streamer, c=[77.0])
        expect_read()
