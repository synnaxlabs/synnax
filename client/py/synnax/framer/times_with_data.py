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
from freighter import UnaryClient
from synnax.channel.retrieve import Retriever
from synnax.telem import CrudeTimeRange, TimeRange


class _Request(BaseModel):
    key: channel.Key
    bounds: TimeRange


class _Response(BaseModel):
    time_ranges: list[TimeRange]


def times_with_data(
    client: UnaryClient,
    retriever: Retriever,
    tr: CrudeTimeRange,
    ch: channel.Key | str | channel.Payload,
) -> list[TimeRange]:
    """Reads the time ranges in tr that a channel holds stored samples for."""
    req = _Request(key=retriever.look_up(ch)[0].key, bounds=TimeRange(tr))
    return client.send("/frame/times-with-data", req, _Response).time_ranges
