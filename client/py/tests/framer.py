#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Builds a framer client for specs that run with no Core."""

import threading
from collections.abc import Iterator, Mapping
from contextlib import AbstractContextManager
from typing import override

from pydantic import BaseModel

from alamos import NOOP
from freighter import AsyncStreamClient, Middleware, StreamClient, UnaryClient
from synnax.channel.payload import Payload
from synnax.channel.retrieve import Retriever
from synnax.exceptions import NotFoundError
from synnax.framer.client import Client
from synnax.framer.deleter import Deleter
from tests.loop import LoopResponse
from x.exceptions import Registry
from x.fs import FilePath
from x.telem import DataType


class ChannelUnaryClient:
    """Answers a channel lookup from a fixed list of channels, as the Core does. The
    lookups of each request are in requests.
    """

    _by_ref: dict[int | str, Payload]

    def __init__(self, channels: list[Payload]) -> None:
        self.replace(channels)
        self.requests: list[list[int | str]] = []

    def replace(self, channels: list[Payload]) -> None:
        """Answers the later lookups from channels."""
        self._by_ref = {}
        for ch in channels:
            self._by_ref[ch.key] = ch
            self._by_ref[ch.handle] = ch

    def use(self, *middleware: Middleware) -> None:
        pass

    def send[Q: BaseModel, R: BaseModel](
        self,
        target: str,
        req: Q,
        res_t: type[R],
        *,
        params: dict[str, str] | None = None,
    ) -> R:
        body = req.model_dump(exclude_none=True, by_alias=True)
        where = body["where"]
        refs: list[int | str] = []
        if "or" in where:
            refs.extend(next(iter(w.values()))["eq"] for w in where["or"])
        elif "and" in where:
            refs.extend(where["and"][0]["path"]["in"])
        else:
            refs.extend(where["key"]["in"])
        self.requests.append(refs)
        missing = [ref for ref in refs if ref not in self._by_ref]
        if body["strict"] and len(missing) > 0:
            raise NotFoundError(f"{missing[0]} does not exist")
        found = [self._by_ref[r].model_dump() for r in refs if r in self._by_ref]
        if body.get("include_path"):
            # Each channel is at the top level.
            found = [{**ch, "path": ch["handle"]} for ch in found]
        return res_t.model_validate({"channels": found})


class SlowUnaryClient(ChannelUnaryClient):
    """Waits for the event loop to answer before it answers. answers holds whether the
    loop answered, for each request. Its channels have names, and the keys from 1.
    """

    def __init__(self, *names: str) -> None:
        super().__init__(
            [
                Payload(key=i, handle=name, data_type=DataType.FLOAT64)
                for i, name in enumerate(names or ("slow",), 1)
            ]
        )
        self._response = LoopResponse()
        self.answers: list[bool] = []

    @override
    def send[Q: BaseModel, R: BaseModel](
        self,
        target: str,
        req: Q,
        res_t: type[R],
        *,
        params: dict[str, str] | None = None,
    ) -> R:
        self._response.request_and_wait()
        self.answers.append(self._response.received)
        return super().send(target, req, res_t, params=params)


class HeldUnaryClient(ChannelUnaryClient):
    """Holds the lookup of one channel until release is set, and sets started when that
    lookup comes. Its channels are a, with key 1, and b, with key 2.
    """

    def __init__(self, held: int | str) -> None:
        super().__init__(
            [
                Payload(key=i, handle=name, data_type=DataType.FLOAT64)
                for i, name in enumerate(("a", "b"), 1)
            ]
        )
        self._held = held
        self.started = threading.Event()
        self.release = threading.Event()

    @override
    def send[Q: BaseModel, R: BaseModel](
        self,
        target: str,
        req: Q,
        res_t: type[R],
        *,
        params: dict[str, str] | None = None,
    ) -> R:
        res = super().send(target, req, res_t, params=params)
        if self._held in self.requests[-1]:
            self.started.set()
            assert self.release.wait(timeout=5)
        return res


class _FakeFileTransport:
    def use(self, *middleware: Middleware) -> None:
        pass

    def upload[R: BaseModel](
        self,
        target: str,
        req: FilePath,
        res_t: type[R],
        *,
        params: Mapping[str, object] | None = None,
        content_type: str | None = None,
    ) -> R:
        raise NotImplementedError

    def download(self, target: str, req: BaseModel, *, dest: FilePath) -> None:
        raise NotImplementedError

    def stream(
        self, target: str, req: BaseModel, *, accept: str
    ) -> AbstractContextManager[Iterator[bytes]]:
        raise NotImplementedError


def framer_client(
    *,
    stream_client: StreamClient,
    async_client: AsyncStreamClient,
    unary: UnaryClient,
) -> Client:
    return Client(
        stream_client=stream_client,
        async_client=async_client,
        unary_client=unary,
        file_transport=_FakeFileTransport(),
        retriever=Retriever(client=unary),
        deleter=Deleter(client=unary, instrumentation=NOOP),
        registry=Registry(),
    )
