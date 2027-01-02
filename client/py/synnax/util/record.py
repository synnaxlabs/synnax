#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Protocol

from synnax.exceptions import ValidationError
from x.uuid import NIL


class _Record[K](Protocol):
    @property
    def key(self) -> K: ...

    @property
    def name(self) -> str: ...

    @property
    def model_fields_set(self) -> set[str]: ...


def key_of[K](kind: str, record: _Record[K]) -> K:
    """Returns the key of a record that a caller passed to name one in the Core.

    :param kind: The word for the record in the error, such as ``"project"``.
    :raises ValidationError: If the record has no key: nobody set it, so it holds its
        default, or it is the zero key, which the Core gives to no record.
    """
    # A default key can be random, so only the set fields tell it from a real one.
    if "key" in record.model_fields_set and record.key not in (0, NIL):
        return record.key
    # A channel can have a handle and no name.
    shown = record.name or getattr(record, "handle", "")
    raise ValidationError(
        f"{kind} {shown!r} has no key, so it names no {kind} in the Core. Use "
        "the one that create or retrieve returns."
    )
