#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Coroutine
from typing import Any, Protocol

from freighter.transport import RQ, RS, AsyncTransport, Transport
from x.codec import Codec


class AsyncStreamReceiver(Protocol[RS]):
    """Protocol for an entity that receives a stream of response asynchronously."""

    def receive(self, *, timeout: float | None = None) -> Coroutine[Any, Any, RS]:
        """
        Receives a response from the stream. It's not safe to call receive concurrently.
        A receive that times out or is canceled loses no data.

        :param timeout: the maximum number of seconds to wait for a response. If None,
            the method waits indefinitely.

        :returns: the next response from the stream.
        :raises freighter.exceptions.EOF: if the server closed the stream nominally.
        :raises TimeoutError: if the timeout is reached.
        :raises Exception: if the server closed the stream abnormally, raises the error
            the server returned, or if the transport fails.
        """
        ...


class StreamReceiver(Protocol[RS]):
    """Protocol for an entity that receives a stream of responses."""

    def receive(self, *, timeout: float | None = None) -> RS:
        """
        Receives a response from the stream. It's not safe to call receive concurrently.

        :param timeout: the maximum amount of time to wait for a response. If None, the
            method will block indefinitely. Not all implementations support this
            parameter.

        :returns: the next response from the stream.
        :raises freighter.exceptions.EOF: if the server closed the stream nominally.
        :raises TimeoutError: if the timeout is reached.
        :raises Exception: if the server closed the stream abnormally, raises the error
            the server returned, or if the transport fails.
        """
        ...

    def received(self) -> bool:
        """
        Checks for a response without a wait.

        :returns: True if receive would return a response or raise the end of the stream
            without a wait. False once receive has raised the end.
        """
        ...


class AsyncStreamSender(Protocol[RQ]):
    """Protocol for an entity that asynchronously sends a stream of requests."""

    async def send(self, request: RQ) -> None:
        """
        Sends a request to the stream. It is not safe to call send concurrently with
        close_send or send.

        :param request: the request to send.
        :raises freighter.exceptions.EOF: if the server closed the stream. The caller
            can discover the error returned by the server by calling receive().
        :raises freighter.exceptions.StreamClosed: if the client called close_send()
        :raises Exception: if the transport fails.
        """
        ...


class StreamSender(Protocol[RQ]):
    """Protocol for an entity that sends a stream of requests."""

    def send(self, request: RQ) -> None:
        """
        Sends a request to the stream. It is not safe to call send concurrently with
        close_send or send.

        :param request: the request to send.
        :raises freighter.exceptions.EOF: if the server closed the stream. The caller
            can discover the error returned by the server by calling receive().
        :raises freighter.exceptions.StreamClosed: if the client called close_send()
        :raises Exception: if the transport fails.
        """
        ...


class AsyncStreamSenderCloser(AsyncStreamSender[RQ], Protocol):
    """
    An extension of the AsyncStreamSender protocol that allows the client to
    asynchronously close the sending direction of the stream when finished issuing
    requests.
    """

    async def close_send(self) -> None:
        """
        Lets the server know no more messages will be sent. If the client attempts to
        call send() after calling close_send(), a freighter.exceptions.StreamClosed
        exception will be raised. close_send is idempotent. If the server has already
        closed the stream, close_send will do nothing.

        After calling close_send, the client is responsible for calling receive() to
        successfully receive the server's acknowledgment.

        :raises Exception: if the transport fails to communicate the closure.
        """
        ...


class StreamSenderCloser(StreamSender[RQ], Protocol):
    """
    An extension of the StreamSender protocol that allows the client to close the
    sending direction of the stream when finished issuing requests.
    """

    def close_send(self) -> None:
        """
        Lets the server know no more messages will be sent. If the client attempts to
        call send() after calling close_send(), a freighter.exceptions.StreamClosed
        exception will be raised. close_send is idempotent. If the server has already
        closed the stream, close_send will do nothing.

        After calling close_send, the client is responsible for calling receive() to
        successfully receive the server's acknowledgment.

        :raises Exception: if the transport fails to communicate the closure.
        """
        ...


class AsyncStream(AsyncStreamSenderCloser[RQ], AsyncStreamReceiver[RS], Protocol):
    """Protocol for an entity that asynchronously sends and receives a stream of
    requests and responses.
    """

    async def close(self) -> None:
        """Closes the connection without waiting for the server to end the stream.
        Frees a stream that failed.
        """
        ...


class Stream(StreamSenderCloser[RQ], StreamReceiver[RS], Protocol):
    """
    Protocol for an entity that sends and receives a stream of requests and responses.
    """

    def close(self) -> None:
        """Closes the connection without waiting for the server to end the stream.
        Frees a stream that failed.
        """
        ...


class AsyncStreamClient(AsyncTransport, Protocol):
    """
    Protocol for an entity that asynchronously sends and receives a stream of requests
    and responses from a server.
    """

    async def stream(
        self, target: str, req_t: type[RQ], res_t: type[RS]
    ) -> AsyncStream[RQ, RS]:
        """
        Dials the target and returns a stream that can be used to issue requests and
        receive responses.

        :param target: The target to dial. In some implementations, this may be an
            endpoint path, or in others, a complete hostname or URL.
        :param req_t: The type of the request being issued. This is used to type check
            outgoing requests.
        :param res_t: The type of the response being received. This is used to type
            check incoming responses.
        :returns: A stream that can be used to issue requests and receive responses.
        """
        ...

    def with_codec(self, codec: Codec) -> "AsyncStreamClient":
        """Returns a client that encodes and decodes stream messages with codec. It
        shares the target and middleware of this client.

        :param codec: The codec for messages on streams that the new client opens.
        """
        ...


class StreamClient(Transport, Protocol):
    """
    Protocol for an entity that synchronously sends and receives a stream of requests
    and responses from a server.
    """

    def stream(self, target: str, req_t: type[RQ], res_t: type[RS]) -> Stream[RQ, RS]:
        """
        Dials the target and returns an open stream that can be used to issue requests
        and receive responses.

        :param target: The target to dial. In some implementations, this may be an
            endpoint path, or in others, a complete hostname or URL.
        :param req_t: The type of the request being issued. This is used to type check
            outgoing requests.
        :param res_t: The type of the response being received. This is used to type
            check incoming responses.
        :returns: An open stream that can be used to issue requests and receive
            responses.
        """
        ...

    def with_codec(self, codec: Codec) -> "StreamClient":
        """Returns a client that encodes and decodes stream messages with codec. It
        shares the target and middleware of this client.

        :param codec: The codec for messages on streams that the new client opens.
        """
        ...
