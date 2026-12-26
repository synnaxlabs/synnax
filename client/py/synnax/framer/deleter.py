#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from pydantic import BaseModel

import synnax.channel.payload as channel
from alamos import Instrumentation, trace
from freighter import UnaryClient
from synnax import project as project_
from synnax.telem import CrudeTimeRange, TimeRange


class _Request(BaseModel):
    keys: list[channel.Key] | tuple[channel.Key, ...] | None = None
    names: list[str] | tuple[str, ...] | None = None
    project: project_.Key | None = None
    bounds: TimeRange


class _Response(BaseModel): ...


class Deleter:
    """
    Deleter is used to delete a time range of telemetry from the data engine.
    """

    _client: UnaryClient
    instrumentation: Instrumentation

    def __init__(
        self, *, client: UnaryClient, instrumentation: Instrumentation
    ) -> None:
        self._client = client
        self.instrumentation = instrumentation

    @trace("debug")
    def delete(
        self,
        channels: channel.Params,
        tr: CrudeTimeRange,
        project: project_.Lookup | None = None,
    ) -> None:
        refs = channel.lookups(channels)
        names = [r for r in refs if isinstance(r, str)]
        req = _Request(
            bounds=TimeRange(tr),
            keys=[r for r in refs if not isinstance(r, str)],
            names=names,
            project=(
                None
                if project is None or len(names) == 0
                else project_.look_up_key(self._client, project)
            ),
        )
        self._client.send("/frame/delete", req, _Response)
