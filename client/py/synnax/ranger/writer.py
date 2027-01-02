#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from alamos import NOOP, Instrumentation, trace
from freighter import Empty, UnaryClient
from synnax.ranger import actions_gen
from synnax.ranger.types_gen import AttachWarning, Key, Payload
from synnax.util import DeleteRequest, DispatchRequest


class _CreateRequest(BaseModel):
    ranges: list[Payload] = []


class _CreateResponse(BaseModel):
    ranges: list[Payload] = []


class _AttachConfigurationRequest(BaseModel):
    key: Key


class _AttachConfigurationResponse(BaseModel):
    warnings: list[AttachWarning]


class Writer:
    _client: UnaryClient
    _no_read_timeout: UnaryClient
    instrumentation: Instrumentation

    def __init__(
        self,
        *,
        client: UnaryClient,
        no_read_timeout: UnaryClient,
        instrumentation: Instrumentation = NOOP,
    ) -> None:
        """
        :param client: Sends the requests that the Core answers by itself.
        :param no_read_timeout: Sends the requests that can wait for the Git host. The
            Core limits that wait, so this client must have no read timeout.
        :param instrumentation: Traces each request.
        """
        self._client = client
        self._no_read_timeout = no_read_timeout
        self.instrumentation = instrumentation

    @trace("debug", key="range.create")
    def create(self, ranges: list[Payload]) -> list[Payload]:
        req = _CreateRequest(ranges=ranges)
        return self._client.send("/range/create", req, _CreateResponse).ranges

    @trace("debug", key="range.attach_configuration")
    def attach_configuration(self, key: Key) -> list[AttachWarning]:
        req = _AttachConfigurationRequest(key=key)
        return self._no_read_timeout.send(
            "/range/attach-configuration", req, _AttachConfigurationResponse
        ).warnings

    @trace("debug", key="range.delete")
    def delete(self, keys: list[Key]) -> None:
        req = DeleteRequest[Key](keys=keys)
        self._client.send("/range/delete", req, Empty)

    @trace("debug", key="range.dispatch")
    def dispatch(self, key: Key, actions: list[actions_gen.Action]) -> None:
        req = DispatchRequest[Key, actions_gen.Action](key=key, actions=actions)
        self._client.send("/range/dispatch", req, Empty)
