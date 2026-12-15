#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import pytest

import freighter
from x.exceptions import Error, ExceptionPayload, Registry


@pytest.fixture
def registry() -> Registry:
    registry = Registry()
    registry.register(freighter.EXCEPTION_PROVIDER)
    return registry


class TestDecode:
    def test_eof(self, registry: Registry) -> None:
        """Should decode a freighter EOF payload."""
        pld = ExceptionPayload(type=freighter.EOF.TYPE, data="EOF")
        assert isinstance(registry.decode(pld), freighter.EOF)

    def test_interrupted(self, registry: Registry) -> None:
        """Should decode an interrupted request into Interrupted with its message."""
        pld = ExceptionPayload(type="freighter.interrupted", data="server stopped")
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.Interrupted)
        assert str(exc) == "server stopped"

    def test_unknown_type(self, registry: Registry) -> None:
        """Should decode an unknown freighter type into a generic Error."""
        pld = ExceptionPayload(type="freighter.unknown", data="unknown error")
        exc = registry.decode(pld)
        assert type(exc) is Error
        assert str(exc) == "unknown error"


class TestEncode:
    def test_unreachable(self, registry: Registry) -> None:
        """Should encode Unreachable with its message."""
        pld = registry.encode(freighter.Unreachable(message="gone"))
        assert pld == ExceptionPayload(type=freighter.Unreachable.TYPE, data="gone")


class TestRoundTrip:
    def test_no_tls(self, registry: Registry) -> None:
        """Should keep NoTLS and its message through an encode and a decode."""
        pld = registry.encode(freighter.NoTLS(message="no TLS"))
        assert pld == ExceptionPayload(type="freighter.no_tls", data="no TLS")
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.NoTLS)
        assert isinstance(exc, freighter.Unreachable)
        assert str(exc) == "no TLS"

    def test_timeout(self, registry: Registry) -> None:
        """Should decode an encoded Timeout into a Timeout with its message."""
        pld = registry.encode(freighter.Timeout("no response"))
        assert pld == ExceptionPayload(type="freighter.timeout", data="no response")
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.Timeout)
        assert str(exc) == "no response"

    def test_http_status(self, registry: Registry) -> None:
        """Should decode an encoded HTTPStatusError with its message and status."""
        pld = registry.encode(freighter.HTTPStatusError("too large", 413))
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.HTTPStatusError)
        assert str(exc) == "too large"
        assert exc.status == 413

    def test_interrupted(self, registry: Registry) -> None:
        """Should decode an encoded Interrupted into an Interrupted with its message."""
        pld = registry.encode(freighter.Interrupted("server stopped"))
        assert pld == ExceptionPayload(
            type="freighter.interrupted", data="server stopped"
        )
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.Interrupted)
        assert str(exc) == "server stopped"
