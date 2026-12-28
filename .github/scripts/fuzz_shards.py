#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

#!/usr/bin/env python3

"""Prints the job matrix that fuzzes every Go target of the repo, as JSON.

Each module gets as many shards as its targets need, so new targets add shards instead
of time.
"""

import json
import math
import re
from pathlib import Path

TARGET = re.compile(r"^func Fuzz[A-Za-z0-9_]+", re.MULTILINE)

# The seconds to fuzz each target. Core has over ten times the targets of the other
# modules, so it takes less time per target.
SECONDS = {"core": 20}
DEFAULT_SECONDS = 60

# The build and start of a target, measured at up to 10 seconds in Core.
OVERHEAD_SECONDS = 10

# The Fuzz step stops at 35 minutes, which leaves room for a slow runner.
SHARD_SECONDS = 28 * 60


def count_targets(root: Path) -> dict[str, int]:
    """Counts the fuzz targets of each Go module below root that has any."""
    modules = {path.parent for path in root.rglob("go.mod")}
    counts: dict[str, int] = {}
    for path in root.rglob("*_test.go"):
        found = len(TARGET.findall(path.read_text(encoding="utf-8")))
        module = next((p for p in path.parents if p in modules), None)
        if found and module is not None:
            name = module.relative_to(root).as_posix()
            counts[name] = counts.get(name, 0) + found
    return counts


def matrix(counts: dict[str, int]) -> list[dict[str, str | int]]:
    """Returns one entry per shard, with enough shards that each one fits its time."""
    entries: list[dict[str, str | int]] = []
    for module, count in sorted(counts.items()):
        seconds = SECONDS.get(module, DEFAULT_SECONDS)
        shards = math.ceil(count * (seconds + OVERHEAD_SECONDS) / SHARD_SECONDS)
        entries.extend(
            {
                "module": module,
                "artifact": module.replace("/", "-"),
                "shard": shard,
                "shards": shards,
                "fuzztime": f"{seconds}s",
            }
            for shard in range(1, shards + 1)
        )
    return entries


if __name__ == "__main__":
    print(json.dumps(matrix(count_targets(Path.cwd()))))
