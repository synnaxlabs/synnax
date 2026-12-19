#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Posts the text of BODY as a comment on a Linear issue, as the Synnax Linear app.

    python3 linear_comment.py SY-####

Needs LINEAR_CLIENT_ID, LINEAR_CLIENT_SECRET, and BODY.
"""

import os
import re
import sys
from collections.abc import Sequence

from linear_app import OpenToken, Send, linear, linear_token, post

COMMENT = """
mutation($input: CommentCreateInput!) { commentCreate(input: $input) { success } }
"""


def comment(
    issue: str, body: str, *, send: Send = post, token: OpenToken = linear_token
) -> None:
    """Posts body on the issue with the key issue, such as SY-42."""
    if not re.fullmatch(r"SY-\d+", issue):
        raise ValueError(f"not a Linear issue key: {issue!r}")
    with token() as t:
        linear(send, t, COMMENT, {"input": {"issueId": issue, "body": body}})


def main(argv: Sequence[str]) -> int:
    if len(argv) != 1:
        sys.exit("usage: linear_comment.py SY-####")
    comment(argv[0], os.environ["BODY"])
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
