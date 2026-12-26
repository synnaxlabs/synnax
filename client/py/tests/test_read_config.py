#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest
from pydantic import ValidationError

import synnax as sy


class TestReadConfigStreamRate:
    def test_lower_default_stream_rate_to_sample_rate(self) -> None:
        """Should lower a default stream rate above the sample rate to it."""
        config = sy.task.ReadConfig(sample_rate=sy.Rate(2))
        assert config.stream_rate == sy.Rate(2)

    def test_lower_stream_rate_to_sample_rate(self) -> None:
        """Should lower a stream rate above the sample rate to it."""
        config = sy.task.ReadConfig(sample_rate=sy.Rate(2), stream_rate=sy.Rate(40))
        assert config.stream_rate == sy.Rate(2)

    def test_keep_stream_rate_at_or_below_sample_rate(self) -> None:
        """Should keep a stream rate at or below the sample rate."""
        config = sy.task.ReadConfig(sample_rate=sy.Rate(100))
        assert config.stream_rate == sy.Rate(5)

    def test_reject_stream_rate_above_1_ghz(self) -> None:
        """Should reject a stream rate above 1 GHz instead of lowering it."""
        with pytest.raises(ValidationError, match="stream_rate"):
            sy.task.ReadConfig(sample_rate=sy.Rate(10), stream_rate=sy.Rate(2e9))

    def test_lower_opcua_default_stream_rate_to_sample_rate(self) -> None:
        """Should lower the OPC UA default stream rate to a lower sample rate."""
        config = sy.opcua.ReadConfig(sample_rate=sy.Rate(2))
        assert config.stream_rate == sy.Rate(2)

    def test_lower_opcua_task_stream_rate_to_sample_rate(self) -> None:
        """Should lower the stream rate of an OPC UA read task to its sample rate."""
        task = sy.opcua.ReadTask(sample_rate=2)
        assert task.config.stream_rate == sy.Rate(2)
