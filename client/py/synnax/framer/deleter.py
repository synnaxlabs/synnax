#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Self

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

    @classmethod
    def create(cls, channels: channel.Params, tr: CrudeTimeRange) -> Self:
        refs = channel.lookups(channels)
        return cls(
            keys=[r for r in refs if not isinstance(r, str)],
            names=[r for r in refs if isinstance(r, str)],
            bounds=TimeRange(tr),
        )


class _PreviewRequest(_Request):
    keep_ranges: bool = False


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
        *,
        keep_ranges: bool = False,
    ) -> None:
        """Deletes the samples of channels in tr. With keep_ranges, the samples inside
        every range stay."""
        # An older Core ignores a field that it does not know, and would delete the
        # samples in the ranges. It answers an unknown route with an error.
        self._client.send(
            "/frame/delete/outside-ranges" if keep_ranges else "/frame/delete",
            _Request.create(channels, tr),
            _Response,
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
        req = _PreviewRequest.create(channels, tr)
        req.keep_ranges = keep_ranges
        return self._client.send("/frame/delete/preview", req, DeletePreview)
