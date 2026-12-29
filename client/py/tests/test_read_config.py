#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
from pydantic import ValidationError as SchemaError

import synnax as sy
from synnax.exceptions import ValidationError

MESSAGE = "stream_rate: must be less than or equal to the sample rate"


class TestReadConfigRates:
    @pytest.mark.parametrize(
        ("rates", "sample_rate", "stream_rate"),
        [
            ({}, 10, 5),
            ({"sample_rate": 2}, 2, 2),
            ({"sample_rate": 100}, 100, 5),
            ({"stream_rate": 50}, 50, 50),
            ({"stream_rate": 1}, 10, 1),
            ({"sample_rate": 2, "stream_rate": 2}, 2, 2),
        ],
    )
    def test_fit_default_to_set_rate(
        self, rates: dict[str, float], sample_rate: float, stream_rate: float
    ) -> None:
        """Should move only the default of a rate that is not set."""
        config = sy.task.ReadConfig.model_validate(rates)
        assert config.sample_rate == sy.Rate(sample_rate)
        assert config.stream_rate == sy.Rate(stream_rate)
        config.validate_save()

    def test_open_stored_stream_rate_above_sample_rate(self) -> None:
        """Should keep both rates of a stored config, and reject them on a save."""
        config = sy.task.ReadConfig.model_validate(
            {"sample_rate": 2, "stream_rate": 40}
        )
        assert config.sample_rate == sy.Rate(2)
        assert config.stream_rate == sy.Rate(40)
        with pytest.raises(ValidationError, match=MESSAGE):
            config.validate_save()

    def test_reject_stream_rate_above_1_ghz(self) -> None:
        """Should name only the stream rate when it is above 1 GHz."""
        with pytest.raises(SchemaError, match="stream_rate"):
            sy.task.ReadConfig(stream_rate=sy.Rate(2e9))


class TestReadTaskRates:
    @pytest.mark.parametrize(
        ("given_sample", "given_stream", "sample_rate", "stream_rate"),
        [(None, None, 50, 25), (2, None, 2, 2), (None, 80, 80, 80)],
    )
    def test_fit_opcua_default_to_set_rate(
        self,
        given_sample: float | None,
        given_stream: float | None,
        sample_rate: float,
        stream_rate: float,
    ) -> None:
        """Should leave a rate that the caller omits to the OPC UA defaults."""
        config = sy.opcua.ReadTask(
            sample_rate=given_sample, stream_rate=given_stream
        ).config
        assert config.sample_rate == sy.Rate(sample_rate)
        assert config.stream_rate == sy.Rate(stream_rate)

    @pytest.mark.parametrize(
        "task_type",
        [
            sy.ethercat.ReadTask,
            sy.labjack.ReadTask,
            sy.logix.ReadTask,
            sy.modbus.ReadTask,
            sy.ni.AnalogReadTask,
            sy.ni.CounterReadTask,
            sy.ni.DigitalReadTask,
            sy.opcua.ReadTask,
        ],
        ids=lambda t: f"{t.__module__.split('.')[1]}.{t.__name__}",
    )
    def test_fit_and_reject_rates_of_each_task(self, task_type: type) -> None:
        """Should fit a default, and refuse to save two set rates that conflict."""
        assert task_type(sample_rate=2).config.stream_rate == sy.Rate(2)
        task = task_type(sample_rate=2, stream_rate=40)
        assert task.config.stream_rate == sy.Rate(40)
        with pytest.raises(ValidationError, match=MESSAGE):
            task.to_payload()

    def test_save_opcua_array_read_without_stream_rate_check(self) -> None:
        """Should save an array read, which does not use the stream rate."""
        task = sy.opcua.ReadTask(
            sample_rate=2,
            stream_rate=40,
            name="Array read",
            sampling=sy.opcua.ArraySampling(size=2),
        )
        task.to_payload()
