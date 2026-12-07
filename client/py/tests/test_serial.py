#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest
from pydantic import ValidationError

import synnax as sy

PORT = {
    "key": "22222222-2222-4222-8222-222222222222",
    "rack": 1,
    "name": "GPS receiver",
    "path": "/dev/ttyUSB0",
    "line": {},
}


@pytest.mark.serial
class TestSerialPort:
    """Tests for the typed serial port schema."""

    def test_parse(self) -> None:
        """Should parse a port and apply the line defaults."""
        port = sy.serial.port.Port.model_validate(PORT)
        assert port.line.baud_rate == 9600
        assert port.line.data_bits == 8
        assert port.line.parity == "none"
        assert port.line.stop_bits == "1"
        assert port.line.flow_control == "none"

    @pytest.mark.parametrize(
        "change",
        [
            {"name": ""},
            {"path": ""},
            {"line": {"data_bits": 4}},
            {"line": {"parity": "third"}},
        ],
    )
    def test_reject_invalid(self, change: dict[str, object]) -> None:
        """Should reject an invalid port."""
        with pytest.raises(ValidationError):
            sy.serial.port.Port.model_validate({**PORT, **change})

    def test_properties_reuse_line(self) -> None:
        """Should parse the legacy properties with the line settings of a port."""
        props = sy.serial.Properties.model_validate({"port": "COM3", "parity": "even"})
        assert props.parity == "even"
        assert props.baud_rate == 9600

    def test_resource_id(self) -> None:
        """Should name the serial port type in its resource ID."""
        assert sy.serial.port.resource_id(uuid4()).type == "serial_port"
