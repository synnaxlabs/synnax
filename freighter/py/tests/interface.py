#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

import ssl
from typing import Any

from pydantic import BaseModel

import freighter
from freighter import URL, AsyncWebsocketClient, HTTPClient, WebsocketClient
from x.codec import JSONCodec
from x.exceptions import ExceptionPayload, Provider, Registry


class Message(BaseModel):
    id: int | None
    message: str | None

    @classmethod
    def new(cls: type[Message]) -> Message:
        return Message(id=None, message=None)


class Error(Exception):
    code: int
    message: str

    def __init__(self, code: int, message: str):
        self.code = code
        self.message = message
        super().__init__(message)


def encode_test_error(exc: Exception) -> ExceptionPayload | None:
    if not isinstance(exc, Error):
        return None
    return ExceptionPayload(type="integration.error", data=f"{exc.code},{exc.message}")


def decode_test_error(encoded: ExceptionPayload) -> Exception | None:
    if encoded.type != "integration.error":
        return None
    data = encoded.data
    assert data is not None
    code, message = data.split(",")
    return Error(int(code), message)


def create_registry() -> Registry:
    """:returns: a registry that decodes Freighter's errors and the test Error."""
    registry = Registry()
    registry.register(freighter.EXCEPTION_PROVIDER)
    registry.register(Provider(encode=encode_test_error, decode=decode_test_error))
    return registry


def create_http_client(url: URL, **kwargs: Any) -> HTTPClient:
    """:returns: a JSON HTTP client of url that decodes the test Error."""
    return HTTPClient(url=url, codec=JSONCodec(), registry=create_registry(), **kwargs)


def create_ws_client(url: URL, **kwargs: Any) -> WebsocketClient:
    """:returns: a JSON websocket client of url that decodes the test Error."""
    return WebsocketClient(
        encoder=JSONCodec(), registry=create_registry(), base_url=url, **kwargs
    )


def create_async_ws_client(url: URL, **kwargs: Any) -> AsyncWebsocketClient:
    """:returns: a JSON async websocket client of url that decodes the test Error."""
    return AsyncWebsocketClient(
        encoder=JSONCodec(), registry=create_registry(), base_url=url, **kwargs
    )


def echo(url: URL, ssl_context: ssl.SSLContext | None) -> Message:
    """Sends a message to the echo route of url and returns the reply."""
    client = create_http_client(url, ssl_context=ssl_context)
    return client.send("/echo", Message(id=1, message="hi"), Message)


def open_stream(url: URL, ssl_context: ssl.SSLContext | None) -> None:
    """Opens a stream to the stream route of url and closes its sending end."""
    client = create_ws_client(url, ssl_context=ssl_context)
    client.stream("/stream", Message, Message).close_send()
