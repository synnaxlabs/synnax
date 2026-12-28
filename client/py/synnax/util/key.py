#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID


def parse_key(text: str) -> UUID | None:
    """Reads the key of a record from a text that can also be its name.

    :returns: The key, or None when the text does not have the format of a key.
    """
    try:
        key = UUID(text)
    except ValueError:
        return None
    # UUID also reads forms that no key has, such as one with no hyphens.
    return key if str(key) == text.lower() else None
