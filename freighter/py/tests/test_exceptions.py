#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import copy
import json
import pickle
from collections.abc import Callable
from concurrent.futures import ProcessPoolExecutor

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

    def test_request_too_large(self, registry: Registry) -> None:
        """Should decode the RequestTooLarge payload that the TypeScript encoder
        writes."""
        data = json.dumps({"message": "m", "size": 4_194_305, "limit": 4_194_304})
        pld = ExceptionPayload(type="freighter.request_too_large", data=data)
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.RequestTooLarge)
        assert str(exc) == "m"
        assert (exc.size, exc.limit) == (4_194_305, 4_194_304)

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

    def test_requires_tls(self, registry: Registry) -> None:
        """Should keep RequiresTLS and its message through an encode and a decode."""
        pld = registry.encode(freighter.RequiresTLS(message="uses TLS"))
        assert pld == ExceptionPayload(type="freighter.requires_tls", data="uses TLS")
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.RequiresTLS)
        assert isinstance(exc, freighter.Unreachable)
        assert str(exc) == "uses TLS"

    def test_timeout(self, registry: Registry) -> None:
        """Should decode an encoded Timeout into a Timeout with its message."""
        pld = registry.encode(freighter.Timeout("no response"))
        assert pld == ExceptionPayload(type="freighter.timeout", data="no response")
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.Timeout)
        assert str(exc) == "no response"

    @pytest.mark.parametrize(
        "exc",
        [
            freighter.RequestTooLarge("too large", 4_194_305, 4_194_304),
            freighter.RequestTooLarge("refused as too large"),
        ],
        ids=["client refusal", "http 413"],
    )
    def test_request_too_large(
        self, registry: Registry, exc: freighter.RequestTooLarge
    ) -> None:
        """Should decode an encoded RequestTooLarge with its message and sizes."""
        decoded = registry.decode(registry.encode(exc))
        assert isinstance(decoded, freighter.RequestTooLarge)
        assert str(decoded) == str(exc)
        assert decoded.size == exc.size
        assert decoded.limit == exc.limit

    def test_http_status(self, registry: Registry) -> None:
        """Should decode an encoded HTTPStatusError with its message and status."""
        pld = registry.encode(freighter.HTTPStatusError("bad gateway", 502))
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.HTTPStatusError)
        assert str(exc) == "bad gateway"
        assert exc.status == 502

    def test_interrupted(self, registry: Registry) -> None:
        """Should decode an encoded Interrupted into an Interrupted with its message."""
        pld = registry.encode(freighter.Interrupted("server stopped"))
        assert pld == ExceptionPayload(
            type="freighter.interrupted", data="server stopped"
        )
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.Interrupted)
        assert str(exc) == "server stopped"

    def test_receive_overflow(self, registry: Registry) -> None:
        """Should decode an encoded ReceiveOverflow with its message."""
        pld = registry.encode(freighter.ReceiveOverflow("too many bytes"))
        assert pld == ExceptionPayload(
            type="freighter.receive_overflow", data="too many bytes"
        )
        exc = registry.decode(pld)
        assert isinstance(exc, freighter.ReceiveOverflow)
        assert str(exc) == "too many bytes"


_COPIED = [
    freighter.Unreachable(target="http://localhost:9090", message="refused"),
    freighter.NoTLS(target="http://localhost:9090", message="no TLS"),
    freighter.HTTPStatusError("[freighter] HTTP 502 from /x: Bad Gateway", 502),
    freighter.RequestTooLarge("too large", 4_194_305, 4_194_304),
    freighter.RequestTooLarge("refused as too large"),
]
_COPIED_IDS = [
    "unreachable",
    "no tls",
    "http status",
    "request too large",
    "request too large for http 413",
]


def _raise(exc: Exception) -> None:
    raise exc


def _same(got: object, want: Exception) -> None:
    assert type(got) is type(want)
    assert str(got) == str(want)
    assert vars(got) == vars(want)


_COPIERS: list[Callable[[Exception], object]] = [
    lambda e: pickle.loads(pickle.dumps(e)),
    copy.copy,
    copy.deepcopy,
]


@pytest.mark.parametrize("exc", _COPIED, ids=_COPIED_IDS)
class TestCopy:
    @pytest.mark.parametrize("copied", _COPIERS, ids=["pickle", "copy", "deepcopy"])
    def test_copy(self, exc: Exception, copied: Callable[[Exception], object]) -> None:
        """Should copy the exception with its type, message, and fields."""
        _same(copied(exc), exc)

    def test_process_pool(self, exc: Exception) -> None:
        """Should raise the exception that a process of a pool raises, with its
        fields."""
        with ProcessPoolExecutor(max_workers=1) as pool:
            with pytest.raises(type(exc)) as raised:
                pool.submit(_raise, exc).result()
        _same(raised.value, exc)
