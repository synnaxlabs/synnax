#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Checks that the time zone data in x/go/tz and x/cpp/tz is the newest IANA release.

Usage: check_zone_data.py
"""

import re
import sys
import urllib.request
from collections.abc import Callable
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
GENERATOR = Path("x/go/tz/gen.go")
VERSION = "https://data.iana.org/time-zones/tzdb/version"
PINNED = re.compile(r'^\s*release\s*=\s*"(\w+)"$', re.MULTILINE)
RELEASE = re.compile(r"\d{4}[a-z]+")


def pinned(generator: str) -> str:
    """Returns the IANA release that the generator pins."""
    match = PINNED.search(generator)
    if match is None:
        raise ValueError(f"{GENERATOR} pins no IANA release.")
    return match[1]


def _fetch() -> str:
    with urllib.request.urlopen(VERSION, timeout=30) as response:
        version: bytes = response.read()
    return version.decode()


def main(root: Path = ROOT, fetch: Callable[[], str] = _fetch) -> int:
    current = pinned((root / GENERATOR).read_text())
    newest = fetch().strip()
    if RELEASE.fullmatch(newest) is None:
        raise ValueError(f"{VERSION} holds no release name.")
    if current != newest:
        print(
            f"::error::The time zone data is IANA {current}, and {newest} is out. "
            f"Change release and releaseSHA256 in {GENERATOR}, then run "
            "'go run gen.go -update' in x/go/tz.",
            file=sys.stderr,
        )
        return 1
    print(f"The time zone data is the newest IANA release, {current}.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
