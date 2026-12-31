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
from typing import TypeAlias

from synnax.channel.types_gen import (
    Key as Key,
    Payload as Payload,
    UnitKey as UnitKey,
    UnitSelection as UnitSelection,
)
from synnax.util import key_of

Params: TypeAlias = Key | str | Payload | Sequence[Key | str | Payload]
"""One channel or a list of channels, each named by a key, a path, or a payload."""

Lookup: TypeAlias = Key | str
"""A channel as a caller names it: a key, or a path that the Core reads."""


def lookups(channels: Params) -> list[Lookup]:
    """Returns the lookup of each channel of channels, in order. A payload gives its
    key, and a string stays a string for the Core to read.

    :raises ValidationError: If a payload has no key.
    """
    items = [channels] if isinstance(channels, (int, str, Payload)) else channels
    return [key_of("channel", c) if isinstance(c, Payload) else c for c in items]


_MAX_KEY = 2**32 - 1
# The lowest key that a channel can have: a key holds its Core above 20 bits.
MIN_KEY = 2**20


def record_lookup(text: str) -> Lookup:
    """Returns the lookup that a string label of a record names, such as a column of a
    table. Text that holds only ASCII digits and fits a key is a key, and any other text
    is a path. Outside a record, a string is always a path.
    """
    if not (text.isascii() and text.isdigit()):
        return text
    key = int(text)
    return key if key <= _MAX_KEY else text
