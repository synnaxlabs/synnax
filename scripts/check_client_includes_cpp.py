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
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
UMBRELLA = '#include "client/cpp/synnax.h"'
USES_CLIENT = re.compile(r"synnax::Synnax\b|client->|->client\b")
PATHS = ("driver", "arc/cpp")
SUFFIXES = {".h", ".hpp", ".cpp", ".cc"}


def check(root: Path) -> list[str]:
    """Returns the files under root that include synnax.h without using the client."""
    bad = []
    for path in PATHS:
        for f in sorted((root / path).rglob("*")):
            if f.suffix not in SUFFIXES or not f.is_file():
                continue
            text = f.read_text(errors="ignore")
            if UMBRELLA in text and not USES_CLIENT.search(text):
                bad.append(str(f.relative_to(root)))
    return bad


def main(root: Path = ROOT) -> int:
    bad = check(root)
    for f in bad:
        print(
            f"{f}: includes client/cpp/synnax.h but does not use the Synnax client. "
            "Include the client modules it uses instead."
        )
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main())
