#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints a Markdown table of the median P50, P99, P100, and throughput of each case
across rounds, and the worst P100 of any round."""

import statistics
import sys
from collections import defaultdict

cases: dict[tuple[str, str, str, int], list[dict[str, str]]] = defaultdict(list)
with open(sys.argv[1]) as f:
    for line in f:
        fields = dict(pair.split("=", 1) for pair in line.split())
        key = (
            fields["proto"],
            fields["side"],
            fields["variant"],
            int(fields["clients"]),
        )
        cases[key].append(fields)


def median(rows: list[dict[str, str]], name: str) -> int:
    return round(statistics.median(float(r[name]) for r in rows))


print(
    "| Protocol | Side | Server | Clients | P50 µs | P99 µs | P100 µs | Worst P100 µs | Calls/s |"
)
print("| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: |")
for (proto, side, variant, clients), rows in sorted(cases.items()):
    worst = max(int(r["p100_us"]) for r in rows)
    print(
        f"| {proto} | {side} | {variant} | {clients} | {median(rows, 'p50_us')} "
        f"| {median(rows, 'p99_us')} | {median(rows, 'p100_us')} | {worst} "
        f"| {median(rows, 'rps')} |"
    )
