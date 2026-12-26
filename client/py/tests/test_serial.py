#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import threading
from uuid import uuid4

import pytest
from pydantic import JsonValue, ValidationError

import synnax as sy
from tests.driver import Driver, read_command, set_reply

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


def _create_scan_task(client: sy.Synnax, rack: sy.Rack) -> sy.Task:
    """Creates the serial scan task of rack, as its Driver does."""
    return client.tasks.create(
        sy.Task(name="Serial Scanner", type="serial_scan", rack=rack.key, internal=True)
    )


def _scan_driver(
    client: sy.Synnax,
    rack: sy.Rack,
    variant: sy.status.Variant,
    message: str,
    description: str = "",
    data: dict[str, JsonValue] | None = None,
) -> Driver:
    """Creates the serial scan task of rack, and answers its next command with a
    status."""
    scan = _create_scan_task(client, rack)

    def answer(ready: threading.Event) -> None:
        cmd = read_command(client, ready)
        assert cmd.task == scan.key
        assert cmd.type == "list_ports"
        set_reply(client, cmd, variant, message, description, data)

    return Driver(answer)


@pytest.mark.serial
class TestListPorts:
    """Tests for the listing of the serial ports that a Driver finds."""

    def test_ports(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should list the ports that the Driver finds."""
        driver = _scan_driver(
            client,
            rack,
            sy.status.VARIANT_SUCCESS,
            "Listed serial ports",
            data={
                "ports": [
                    {"path": "/dev/ttyS0"},
                    {"path": "/dev/ttyUSB0", "description": "FT232R USB UART"},
                ]
            },
        )
        assert client.serial.list_ports(rack.key) == [
            sy.serial.ListedPort(path="/dev/ttyS0"),
            sy.serial.ListedPort(path="/dev/ttyUSB0", description="FT232R USB UART"),
        ]
        driver.join()

    def test_no_ports(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should list no ports when the Driver finds none."""
        driver = _scan_driver(
            client,
            rack,
            sy.status.VARIANT_SUCCESS,
            "Listed serial ports",
            data={"ports": []},
        )
        assert client.serial.list_ports(rack.key) == []
        driver.join()

    def test_failure(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise the reason when the Driver cannot list its ports."""
        reason = "failed to list serial ports: Permission denied"
        driver = _scan_driver(
            client,
            rack,
            sy.status.VARIANT_ERROR,
            "Failed to list serial ports",
            reason,
        )
        with pytest.raises(RuntimeError) as err:
            client.serial.list_ports(rack.key)
        assert str(err.value) == f"Failed to list serial ports: {reason}"
        driver.join()

    def test_timeout(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise when no Driver answers within the timeout."""
        _create_scan_task(client, rack)
        with pytest.raises(TimeoutError, match="acknowledge list_ports command"):
            client.serial.list_ports(rack.key, timeout=0.1)

    def test_no_scan_task(self, client: sy.Synnax, rack: sy.Rack) -> None:
        """Should raise when the rack has no serial scan task."""
        with pytest.raises(sy.NotFoundError, match="serial_scan"):
            client.serial.list_ports(rack.key)
