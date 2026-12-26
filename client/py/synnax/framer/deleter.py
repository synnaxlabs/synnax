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
from synnax.framer.usage import DeletePreview
from synnax.telem import CrudeTimeRange, TimeRange


class _Request(BaseModel):
    keys: list[channel.Key]
    names: list[str]
    bounds: TimeRange
    keep_ranges: bool


class _Response(BaseModel): ...


def _create_request(
    channels: channel.Params, tr: CrudeTimeRange, keep_ranges: bool
) -> _Request:
    refs = channel.lookups(channels)
    return _Request(
        keys=[r for r in refs if not isinstance(r, str)],
        names=[r for r in refs if isinstance(r, str)],
        bounds=TimeRange(tr),
        keep_ranges=keep_ranges,
    )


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
        *,
        keep_ranges: bool = False,
    ) -> None:
        """Deletes the samples of channels in tr. With keep_ranges, the samples inside
        every range stay."""
        self._client.send(
            "/frame/delete", _create_request(channels, tr, keep_ranges), _Response
        )

    @trace("debug")
    def preview(
        self,
        channels: channel.Params,
        tr: CrudeTimeRange,
        *,
        keep_ranges: bool = False,
    ) -> DeletePreview:
        """Returns what a delete with the same arguments would take."""
        return self._client.send(
            "/frame/delete/preview",
            _create_request(channels, tr, keep_ranges),
            DeletePreview,
        )
