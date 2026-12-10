#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Prints a Markdown table of the median P50, P99, P100, and throughput of each case
of the Go HTTP bench across rounds, the worst P100 of any round, and the HTTP versions
that the server chose. The base and head rows of a case are next to each other."""

import statistics
import sys
from collections import defaultdict
from collections.abc import Iterable

Case = tuple[str, str, int, int, int, str, str]
Row = dict[str, str]


def parse(lines: Iterable[str]) -> dict[Case, list[Row]]:
    """Groups the result lines of each round by mode, protocol, added round trip,
    connection limit, clients, side, and server. A line from before the load generator
    printed the mode, the round trip, and the limit counts them as unary and 0."""
    cases: dict[Case, list[Row]] = defaultdict(list)
    for line in lines:
        if not line.strip():
            continue
        fields = dict(pair.split("=", 1) for pair in line.split())
        key = (
            fields.get("mode", "unary"),
            fields["proto"],
            int(fields.get("rtt_ms", "0")),
            int(fields.get("conns", "0")),
            int(fields["clients"]),
            fields["side"],
            fields["variant"],
        )
        cases[key].append(fields)
    return cases


def median(rows: list[Row], name: str) -> int:
    return round(statistics.median(float(r[name]) for r in rows))


def table(cases: dict[Case, list[Row]]) -> list[str]:
    lines = [
        "| Mode | Protocol | RTT ms | Conns | Clients | Side | Server | Got | P50 µs "
        "| P99 µs | P100 µs | Worst P100 µs | Calls/s |",
        "| --- | --- | ---: | ---: | ---: | --- | --- | --- | ---: | ---: | ---: "
        "| ---: | ---: |",
    ]
    for (mode, proto, rtt, conns, clients, side, variant), rows in sorted(
        cases.items()
    ):
        worst = max(int(r["p100_us"]) for r in rows)
        got = ",".join(sorted({r.get("negotiated", "-") for r in rows}))
        lines.append(
            f"| {mode} | {proto} | {rtt} | {conns or '-'} | {clients} | {side} "
            f"| {variant} | {got} | {median(rows, 'p50_us')} "
            f"| {median(rows, 'p99_us')} | {median(rows, 'p100_us')} "
            f"| {worst} | {median(rows, 'rps')} |"
        )
    return lines


def main(argv: list[str]) -> int:
    with open(argv[0]) as f:
        print("\n".join(table(parse(f))))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
