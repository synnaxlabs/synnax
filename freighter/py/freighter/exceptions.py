#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import json
from typing import override

from x.exceptions import Error, ExceptionPayload, Provider

_FREIGHTER_EXCEPTION_TYPE = "freighter."


class Unreachable(Error):
    """Raised when a target is unreachable."""

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "unreachable"

    target: str
    message: str

    def __init__(self, *, target: str = "", message: str = "Unreachable"):
        self.target = target
        self.message = message
        super().__init__(message)

    @override
    def __str__(self) -> str:
        return self.message


class NoTLS(Unreachable):
    """Raised when a client that uses TLS reaches a target that does not."""

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "no_tls"


class RequiresTLS(Unreachable):
    """Raised when a client without TLS reaches a target that uses TLS, and the client
    does not get through.
    """

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "requires_tls"


class HTTPStatusError(Error):
    """Raised when a target answers with an HTTP status that carries no error that the
    client decodes. status is the HTTP status, such as 502 from a proxy that cannot
    reach the target. An HTTP 413 gives a RequestTooLarge.
    """

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "http_status"

    status: int

    def __init__(self, message: str, status: int):
        self.status = status
        super().__init__(message)


class RequestTooLarge(Error):
    """Raised when a request body is larger than its target takes: by the client
    before it sends the request, with size and limit set, or for the target's HTTP
    413, with neither set. size is the size of the body in bytes, and limit the
    largest body in bytes that the client sends.
    """

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "request_too_large"

    size: int | None
    limit: int | None

    def __init__(self, message: str, size: int | None = None, limit: int | None = None):
        self.size = size
        self.limit = limit
        super().__init__(message)


class Timeout(Error):
    """Raised when a target sends no response within the timeout. The target may still
    run the request, so a retry is not safe.
    """

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "timeout"


class Interrupted(Error):
    """Raised when a target stops while it handles a request. The request may or may
    not have taken effect, so a retry is not safe.
    """

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "interrupted"


class ReceiveOverflow(Error):
    """Raised when a stream holds more bytes of unread messages than its limit, or when
    a response is larger than the client reads into memory."""

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "receive_overflow"


class StreamClosed(Error):
    """Raised when a stream is closed."""

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "stream_closed"

    @override
    def __str__(self) -> str:
        return "StreamClosed"


class EOF(Error):
    """Raised when a stream reaches end-of-file."""

    TYPE = _FREIGHTER_EXCEPTION_TYPE + "eof"

    @override
    def __str__(self) -> str:
        return "EOF"


def _freighter_encode(exc: Exception) -> ExceptionPayload | None:
    if isinstance(exc, NoTLS):
        return ExceptionPayload(type=NoTLS.TYPE, data=exc.message)
    if isinstance(exc, RequiresTLS):
        return ExceptionPayload(type=RequiresTLS.TYPE, data=exc.message)
    if isinstance(exc, Unreachable):
        return ExceptionPayload(type=Unreachable.TYPE, data=exc.message)
    if isinstance(exc, HTTPStatusError):
        data = json.dumps({"message": str(exc), "status": exc.status})
        return ExceptionPayload(type=HTTPStatusError.TYPE, data=data)
    if isinstance(exc, RequestTooLarge):
        sizes = {"size": exc.size, "limit": exc.limit}
        fields = {"message": str(exc)} | {
            k: v for k, v in sizes.items() if v is not None
        }
        return ExceptionPayload(type=RequestTooLarge.TYPE, data=json.dumps(fields))
    if isinstance(exc, Timeout):
        return ExceptionPayload(type=Timeout.TYPE, data=str(exc))
    if isinstance(exc, Interrupted):
        return ExceptionPayload(type=Interrupted.TYPE, data=str(exc))
    if isinstance(exc, ReceiveOverflow):
        return ExceptionPayload(type=ReceiveOverflow.TYPE, data=str(exc))
    if isinstance(exc, StreamClosed):
        return ExceptionPayload(type=StreamClosed.TYPE, data=str(exc))
    if isinstance(exc, EOF):
        return ExceptionPayload(type=EOF.TYPE, data=str(exc))
    return None


def _freighter_decode(exc: ExceptionPayload) -> Exception | None:
    if exc.type == Unreachable.TYPE:
        return Unreachable(message=exc.data) if exc.data is not None else Unreachable()
    if exc.type == NoTLS.TYPE:
        return NoTLS(message=exc.data) if exc.data is not None else NoTLS()
    if exc.type == RequiresTLS.TYPE:
        return RequiresTLS(message=exc.data) if exc.data is not None else RequiresTLS()
    if exc.type == HTTPStatusError.TYPE and exc.data is not None:
        data = json.loads(exc.data)
        return HTTPStatusError(data["message"], data["status"])
    if exc.type == RequestTooLarge.TYPE and exc.data is not None:
        data = json.loads(exc.data)
        return RequestTooLarge(data["message"], data.get("size"), data.get("limit"))
    if exc.type == Timeout.TYPE:
        return Timeout(exc.data) if exc.data is not None else Timeout()
    if exc.type == Interrupted.TYPE:
        return Interrupted(exc.data) if exc.data is not None else Interrupted()
    if exc.type == ReceiveOverflow.TYPE:
        return ReceiveOverflow(exc.data) if exc.data is not None else ReceiveOverflow()
    if exc.type == StreamClosed.TYPE:
        return StreamClosed()
    if exc.type == EOF.TYPE:
        return EOF()
    return None


EXCEPTION_PROVIDER = Provider(encode=_freighter_encode, decode=_freighter_decode)
"""Encodes and decodes the exceptions that Freighter raises."""
