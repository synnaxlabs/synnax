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

from x.net import Address, BindAddress, Endpoint, host_port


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


class TestEndpoint:
    """Tests for the network endpoint type."""

    def test_parses_a_host_and_a_port(self) -> None:
        """Should keep the host and the port."""
        endpoint = Endpoint.model_validate({"host": "fe80::1%eth0", "port": 502})
        assert endpoint.host == "fe80::1%eth0"
        assert endpoint.port == 502

    @pytest.mark.parametrize(
        "endpoint",
        [
            {"port": 502},
            {"host": "plc:502", "port": 502},
            {"host": "[::1]", "port": 502},
            {"host": "plc"},
            {"host": "plc", "port": 0},
            {"host": "a" * 254, "port": 502},
        ],
    )
    def test_rejects_an_invalid_endpoint(self, endpoint: dict[str, object]) -> None:
        """Should reject no host, a host that is not a host, and no or a zero port."""
        with pytest.raises(ValidationError):
            Endpoint.model_validate(endpoint)


class TestBindAddress:
    """Tests for the bind address type."""

    @pytest.mark.parametrize(
        "bind",
        [
            {},
            {"host": "10.0.0.1"},
            {"host": "::"},
            {"host": "fe80::1%eth0"},
            {"port": 5000},
        ],
    )
    def test_accepts_a_valid_bind_address(self, bind: dict[str, object]) -> None:
        """Should accept an absent or IP literal host and an absent or nonzero port."""
        BindAddress.model_validate(bind)

    @pytest.mark.parametrize(
        "bind",
        [
            {"host": "localhost"},
            {"host": "[::1]"},
            {"host": "10.0.0.256"},
            {"host": ""},
            {"port": 0},
        ],
    )
    def test_rejects_an_invalid_bind_address(self, bind: dict[str, object]) -> None:
        """Should reject a hostname, brackets, a bad IP address, and port 0."""
        with pytest.raises(ValidationError):
            BindAddress.model_validate(bind)
