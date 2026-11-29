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

from x.net import Address, host_port


class TestAddress:
    """Tests for the network address type."""

    def test_parses_an_address_with_no_port(self) -> None:
        """Should leave an absent port as None."""
        address = Address.model_validate({"host": "kafka.example.com"})
        assert address.host == "kafka.example.com"
        assert address.port is None

    def test_parses_an_address_with_a_port(self) -> None:
        """Should keep the port of an address."""
        assert Address.model_validate({"host": "10.0.0.2", "port": 502}).port == 502

    @pytest.mark.parametrize(
        "host",
        [
            "kafka.example.com",
            "localhost",
            "example.com.",
            "_srv.example.com",
            "192.168.1.10",
            "0.0.0.0",
            "255.255.255.255",
            "fe80::1",
            "2001:0db8:0000:0000:0000:ff00:0042:8329",
            "::1",
            "::",
            "fe80::1%eth0",
            "::ffff:10.0.0.1",
            "64:ff9b::192.0.2.33",
            "64:ff9b::1:192.0.2.33",
            "1:2:3:4:5::1.2.3.4",
            "3dprinter",
            "plc.1756-enbt",
        ],
    )
    def test_accepts_a_valid_host(self, host: str) -> None:
        """Should accept a hostname, an IPv4 address, or an IPv6 address."""
        assert Address.model_validate({"host": host}).host == host

    @pytest.mark.parametrize(
        "host",
        [
            "tcp://plc.example.com",
            "plc.example.com:502",
            "plc.example.com/a",
            "  ",
            "999.999.999.999",
            "1.2.3",
            "1::2::3",
            "1:2:3:4:5:6:7:8:9",
            "[::1]",
            "a..b",
            ".example.com",
            "-plc.example.com",
            "plc-.example.com",
            "a" * 64 + ".com",
            "plc.123",
            "123",
            "1:2:3:4:5:6::1.2.3.4",
            "fe80::1%",
            "10.0.0.1%eth0",
        ],
    )
    def test_rejects_an_invalid_host(self, host: str) -> None:
        """Should reject a host that is not a hostname or an IP address."""
        with pytest.raises(ValidationError):
            Address.model_validate({"host": host})

    @pytest.mark.parametrize(
        "address",
        [
            {},
            {"host": ""},
            {"host": "a" * 254},
            {"host": "plc", "port": 0},
            {"host": "plc", "port": 65536},
        ],
    )
    def test_rejects_an_invalid_address(self, address: dict[str, object]) -> None:
        """Should reject no host, an empty or long host, and a port out of range."""
        with pytest.raises(ValidationError):
            Address.model_validate(address)


class TestHostPort:
    """Tests for formatting a host and a port."""

    @pytest.mark.parametrize(
        ("host", "port", "expected"),
        [
            ("localhost", 9090, "localhost:9090"),
            ("10.0.0.2", 502, "10.0.0.2:502"),
            ("::1", 9090, "[::1]:9090"),
            ("fe80::1%eth0", 4840, "[fe80::1%eth0]:4840"),
            ("[::1]", 9090, "[::1]:9090"),
        ],
    )
    def test_formats(self, host: str, port: int, expected: str) -> None:
        """Should join the host and port, with an IPv6 host in brackets."""
        assert host_port(host, port) == expected
