#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Writes a patched copy of a libplctag source file.

Usage: patch.py <source> <output>

Each patch replaces text that must occur exactly once in the source, so an upgrade that
changes the text fails the build instead of skipping the patch.
"""

import os
import sys

INCLUDE_STRING = (
    """#include <stdbool.h>
""",
    """#include <stdbool.h>
#include <string.h>
""",
)

# A tag keeps the type of its first read and skips the type bytes of each later reply.
# When a program download changes the type, the tag then reports the new bytes under the
# old type. The patch checks the type bytes of every reply, so such a read fails with
# PLCTAG_ERR_NO_MATCH, which no other read of a Logix tag returns.
CHECK_READ_TYPE = (
    """            /* skip past the type data */
            data += (tag->encoded_type_info_size);
""",
    """            if(payload_size >= tag->encoded_type_info_size
               && memcmp(data, tag->encoded_type_info,
                         (size_t)tag->encoded_type_info_size) != 0) {
                pdebug(DEBUG_MODULE_AB_EIP_CIP, DEBUG_WARN, tag->tag_id,
                       "The type of the tag changed on the controller.");
                rc = PLCTAG_ERR_NO_MATCH;
                break;
            }

            /* skip past the type data */
            data += (tag->encoded_type_info_size);
""",
)

PATCHES = {"eip_cip.c": [INCLUDE_STRING, CHECK_READ_TYPE]}

source, output = sys.argv[1:]
with open(source) as f:
    text = f.read()
for old, new in PATCHES[os.path.basename(source)]:
    if text.count(old) != 1:
        sys.exit(f"{source}: the patch text occurs {text.count(old)} times, not once")
    text = text.replace(old, new)
with open(output, "w", newline="\n") as f:
    f.write(text)
