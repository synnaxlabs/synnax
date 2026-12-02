#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from __future__ import annotations

from collections.abc import Sequence
from typing import TypeAlias, cast

from synnax import resource
from synnax.channel.types_gen import (
    Key as Key,
    Operation as Operation,
    Payload as Payload,
)
from x.lists import normalize

_RESOURCE_TYPE = resource.ID(type="channel")


def _resource_id(key: Key) -> resource.ID:
    return resource.ID(type=_RESOURCE_TYPE.type, key=str(key))


Params: TypeAlias = Key | str | Payload | Sequence[Key | str | Payload]
"""One channel or a list of channels, each named by a key, a path, or a payload."""

Lookup: TypeAlias = Key | str
"""A channel as a caller names it: a key, or a path that the Core reads."""


def lookups(channels: Params) -> list[Lookup]:
    """Returns the lookup of each channel of channels, in order. A payload gives its
    key, and a string stays a string for the Core to read.
    """
    return [
        c.key if isinstance(c, Payload) else cast(Lookup, c)
        for c in normalize(channels)
    ]
