#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Reports C++ files outside the client that include `client/cpp/synnax.h` without
using the `Synnax` client.

`synnax.h` includes every client module, so each file that includes it parses all of
them. A file that uses only some modules includes those, such as
`client/cpp/channel/channel.h`. A file uses the client when it names
`synnax::Synnax` or calls through a `client` pointer.

    python3 scripts/check_client_includes_cpp.py
"""

import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
UMBRELLA = '#include "client/cpp/synnax.h"'
USES_CLIENT = re.compile(r"synnax::Synnax\b|client->|->client\b")
PATHS = ("driver", "arc/cpp")


def main() -> int:
    files = subprocess.run(
        ["git", "grep", "-l", "-F", UMBRELLA, "--", *PATHS],
        cwd=ROOT,
        capture_output=True,
        text=True,
        check=False,
    ).stdout.split()
    bad = [f for f in files if not USES_CLIENT.search((ROOT / f).read_text())]
    for f in bad:
        print(
            f"{f}: includes client/cpp/synnax.h but does not use the Synnax client. "
            "Include the client modules it uses instead."
        )
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
