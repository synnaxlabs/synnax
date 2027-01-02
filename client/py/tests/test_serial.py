#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Iterator
from uuid import uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.driver import answer_scan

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

    def test_resource_id(self) -> None:
        """Should name the serial port type in its resource ID."""
        assert sy.serial.port.resource_id(uuid4()).type == "serial_port"


@pytest.fixture
def scan_task(client: sy.Synnax, silent_rack: sy.Rack) -> Iterator[sy.Task]:
    """The serial scan task of a rack, as its Driver creates it."""
    scan = client.tasks.create(
        sy.Task(
            name="Serial Scanner",
            type="serial_scan",
            rack=silent_rack.key,
            internal=True,
        )
    )
    yield scan
    client.tasks.delete(scan.key)


@pytest.mark.serial
class TestListPorts:
    """Tests for the listing of the serial ports that a Driver finds."""

    def test_ports(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should list the ports that the Driver finds."""
        driver = answer_scan(
            client,
            scan_task,
            "list_ports",
            sy.status.VARIANT_SUCCESS,
            "Listed serial ports",
            data={
                "ports": [
                    {"path": "/dev/ttyS0"},
                    {"path": "/dev/ttyUSB0", "description": "FT232R USB UART"},
                ]
            },
        )
        assert client.serial.list_ports(silent_rack.key) == [
            sy.serial.ListedPort(path="/dev/ttyS0"),
            sy.serial.ListedPort(path="/dev/ttyUSB0", description="FT232R USB UART"),
        ]
        driver.join()

    def test_no_ports(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should list no ports when the Driver finds none."""
        driver = answer_scan(
            client,
            scan_task,
            "list_ports",
            sy.status.VARIANT_SUCCESS,
            "Listed serial ports",
            data={"ports": []},
        )
        assert client.serial.list_ports(silent_rack.key) == []
        driver.join()

    def test_failure(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should raise the reason when the Driver cannot list its ports."""
        reason = "failed to read /sys: Permission denied"
        driver = answer_scan(
            client,
            scan_task,
            "list_ports",
            sy.status.VARIANT_ERROR,
            "Failed to list serial ports",
            reason,
        )
        with pytest.raises(RuntimeError) as err:
            client.serial.list_ports(silent_rack.key)
        assert str(err.value) == f"Failed to list serial ports: {reason}"
        driver.join()

    def test_timeout(
        self, client: sy.Synnax, silent_rack: sy.Rack, scan_task: sy.Task
    ) -> None:
        """Should raise when no Driver answers within the timeout."""
        with pytest.raises(TimeoutError, match="acknowledge list_ports command"):
            client.serial.list_ports(silent_rack.key, timeout=0.1)

    def test_no_scan_task(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise when the rack has no serial scan task."""
        with pytest.raises(sy.NotFoundError, match="serial_scan"):
            client.serial.list_ports(rack.key)
