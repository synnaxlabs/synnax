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

# The session notes that the controller closed an idle connection, and reads the note on
# its next pass. When a request starts in between, that request fails first and the note
# stays, so the session drops the next connection after its first reply and waits up to
# connection_retry_max_delay_ms again. The patch forgets the note with the socket.
FORGET_PEER_CLOSED = (
    """    session_close_socket(session);

    /* a refusal waits""",
    """    session_close_socket(session);
    sm->peer_closed = false;

    /* a refusal waits""",
)

# The first read of a tag can fail before plc_tag_create_ex returns, such as when the
# controller refuses the path. The library then destroys the tag and returns only the
# error, so the state of the connection, which tells a wrong path from a missing tag, is
# lost. The patch returns the tag to a caller that does not wait, and the callback gets
# the error, as for a read that fails a moment later.
KEEP_FAILED_TAG = (
    """    /* check to see if there was an error during tag creation. */
    if(rc != PLCTAG_STATUS_OK && rc != PLCTAG_STATUS_PENDING) {""",
    """    /* check to see if there was an error during tag creation. */
    if((timeout > 0 || !tag_callback_func) && rc != PLCTAG_STATUS_OK
       && rc != PLCTAG_STATUS_PENDING) {""",
)

PATCHES = {
    "eip_cip.c": [INCLUDE_STRING, CHECK_READ_TYPE],
    "lib.c": [KEEP_FAILED_TAG],
    "session.c": [FORGET_PEER_CLOSED],
}

source, output = sys.argv[1:]
with open(source) as f:
    text = f.read()
for old, new in PATCHES[os.path.basename(source)]:
    if text.count(old) != 1:
        sys.exit(f"{source}: the patch text occurs {text.count(old)} times, not once")
    text = text.replace(old, new)
with open(output, "w", newline="\n") as f:
    f.write(text)
