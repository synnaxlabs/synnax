#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Writes an hour of history and then live data to `qa_*` channels until killed.

Usage: uv run python qa/live.py PORT [--no-history]
"""

import argparse

import numpy as np

import synnax as sy

RATE = 50
HISTORY = sy.TimeSpan.HOUR
STEP = int(sy.TimeSpan.SECOND) // RATE


def stamps(start: sy.Timestamp, count: int) -> np.ndarray:
    """Returns count exact stamps from start, RATE per second."""
    return int(start) + np.arange(count, dtype=np.int64) * STEP


def frame(stamps: np.ndarray) -> dict[str, np.ndarray]:
    # The phase comes from the stamp, so the signals stay smooth across a restart.
    t = stamps / int(sy.TimeSpan.SECOND)
    rng = np.random.default_rng()
    return {
        "time": stamps,
        "qa_sine": np.sin(t / 10) * 50 + 50,
        "qa_noise": rng.normal(20, 2, t.size),
        "qa_square": (np.sin(t / 30) > 0).astype(np.uint8),
    }


def main(port: int, history: bool) -> None:
    client = sy.Synnax(
        host="localhost",
        port=port,
        username="synnax",
        password="synnax-test-password",
        insecure=True,
    )
    signals = frame(np.zeros(1, dtype=np.int64))
    del signals["time"]
    for name, data in signals.items():
        client.channels.create(
            name=name,
            data_type=data.dtype,
            retrieve_if_name_exists=True,
        )
    end = sy.Timestamp.now()
    if history:
        start = end - HISTORY
        count = int(HISTORY.seconds * RATE)
        client.write(start, frame(stamps(start, count)))
        client.ranges.create(name="QA history", time_range=sy.TimeRange(start, end))
    loop = sy.Loop(sy.Rate.HZ * RATE)
    with client.open_writer(end, list(signals)) as writer:
        while loop.wait():
            writer.write(frame(np.array([int(sy.Timestamp.now())], dtype=np.int64)))


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("port", type=int)
    parser.add_argument(
        "--no-history",
        action="store_true",
        help="Write only live data, as after a Core restart.",
    )
    args = parser.parse_args()
    main(args.port, not args.no_history)
