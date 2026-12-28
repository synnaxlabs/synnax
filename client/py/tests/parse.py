#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from collections.abc import Sequence
from typing import Any

from pydantic import BaseModel


def assert_parsed(config: Any, channels: Sequence[dict[str, Any]]) -> None:
    """Asserts that config parsed each input channel in order, into a class that
    defines each input field and holds its input value."""
    parsed: list[BaseModel] = config.channels
    for ch, data in zip(parsed, channels, strict=True):
        assert set(data) <= set(type(ch).model_fields)
        dumped = ch.model_dump(mode="json")
        assert {k: dumped[k] for k in data} == data
