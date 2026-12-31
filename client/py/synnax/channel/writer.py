#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

from alamos import Instrumentation, trace
from freighter import Empty, UnaryClient
from synnax import group as group_, project as project_
from synnax.channel import actions
from synnax.channel.payload import Key, Params, Payload, lookups
from synnax.channel.types_gen import New
from synnax.transport import send_batch
from synnax.util import DispatchRequest
from x import patch


class _CreateRequest(BaseModel):
    channels: list[New]
    retrieve_if_name_exists: bool


class _Response(BaseModel):
    channels: list[Payload]


class _DeleteRequest(BaseModel):
    keys: list[Key] | tuple[Key, ...] | None = None
    names: list[str] | tuple[str, ...] | None = None
    project: project_.Key | None = None


_DispatchRequest = DispatchRequest[Key, actions.Action]


class Writer:
    _client: UnaryClient
    instrumentation: Instrumentation

    def __init__(
        self,
        *,
        client: UnaryClient,
        instrumentation: Instrumentation,
    ):
        self._client = client
        self.instrumentation = instrumentation

    @trace("debug")
    def create(
        self,
        channels: list[New],
        retrieve_if_name_exists: bool,
    ) -> list[Payload]:
        req = _CreateRequest(
            channels=channels, retrieve_if_name_exists=retrieve_if_name_exists
        )
        return self._client.send("/channel/create", req, _Response).channels

    @trace("debug")
    def delete(self, channels: Params, project: project_.Lookup | None = None) -> None:
        refs = lookups(channels)
        names = [r for r in refs if isinstance(r, str)]
        req = _DeleteRequest(
            keys=[r for r in refs if not isinstance(r, str)],
            names=names,
            project=(
                None
                if project is None or len(names) == 0
                else project_.look_up_key(self._client, project)
            ),
        )
        self._client.send("/channel/delete", req, Empty)

    @trace("debug")
    def rename(
        self, keys: list[Key] | tuple[Key, ...], names: list[str] | tuple[str, ...]
    ) -> None:
        reqs = [
            _DispatchRequest(
                key=k, actions=[actions.rename(actions.RenamePayload(name=n))]
            )
            for k, n in zip(keys, names, strict=True)
        ]
        send_batch(self._client, "/channel/dispatch", reqs)

    @trace("debug")
    def set_group(self, keys: list[Key], group: group_.Key | None) -> None:
        value = None if group is None else str(group)
        action = actions.set(patch.Set(path=["group"], value=value))
        reqs = [_DispatchRequest(key=k, actions=[action]) for k in keys]
        send_batch(self._client, "/channel/dispatch", reqs)
