#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

"""Throwaway: runs mypy and samples the memory and CPU of the machine."""

import os
import re
import subprocess
import sys
import time

EVERY = 5


def out(*args: str) -> str:
    return subprocess.run(args, capture_output=True, text=True).stdout


def tree(root: int) -> tuple[int, float, float, int]:
    """Returns the RSS in MB and CPU % of root and its children, the CPU % of all
    processes, and the count of the tree."""
    rows = [
        line.split() for line in out("ps", "-axo", "pid=,ppid=,rss=,%cpu=").splitlines()
    ]
    pids = {root}
    while True:
        more = {int(r[0]) for r in rows if int(r[1]) in pids} - pids
        if not more:
            break
        pids |= more
    mine = [r for r in rows if int(r[0]) in pids]
    return (
        sum(int(r[2]) for r in mine) // 1024,
        sum(float(r[3]) for r in mine),
        sum(float(r[3]) for r in rows),
        len(mine),
    )


def memory() -> dict[str, float]:
    text = out("vm_stat")
    page = int(re.search(r"page size of (\d+)", text).group(1))
    mb = {k: int(v) * page / 2**20 for k, v in re.findall(r"(.+?):\s+(\d+)\.", text)}
    swap = re.search(r"used = ([\d.]+)M", out("sysctl", "vm.swapusage"))
    return {
        "available": sum(
            mb[f"Pages {k}"] for k in ("free", "inactive", "speculative", "purgeable")
        ),
        "free": mb["Pages free"],
        "compressor": mb["Pages occupied by compressor"],
        "swap": float(swap.group(1)) if swap else -1,
        "pressure": float(
            out("sysctl", "-n", "kern.memorystatus_vm_pressure_level") or -1
        ),
    }


def main() -> int:
    print("before", {k: round(v) for k, v in memory().items()}, os.getloadavg())
    start = time.monotonic()
    done = subprocess.Popen([sys.executable, "-m", "mypy", *sys.argv[1:]])
    samples = []
    while done.poll() is None:
        rss, cpu, total, count = tree(done.pid)
        row = {
            "t": round(time.monotonic() - start),
            "rss": rss,
            "cpu": round(cpu),
            "all_cpu": round(total),
            "procs": count,
            "load": round(os.getloadavg()[0], 1),
            **{k: round(v) for k, v in memory().items()},
        }
        samples.append(row)
        if len(samples) % 6 == 1:
            print(row, flush=True)
            top = out("ps", "-Aro", "%cpu=,time=,comm=").splitlines()[:6]
            print("top", [" ".join(x.split()) for x in top], flush=True)
        time.sleep(EVERY)
    print("exit", done.returncode, "seconds", round(time.monotonic() - start))
    for key in (
        "rss",
        "cpu",
        "all_cpu",
        "procs",
        "load",
        "compressor",
        "swap",
        "pressure",
    ):
        print("max", key, max(s[key] for s in samples))
    for key in ("available", "free"):
        print("min", key, min(s[key] for s in samples))
    return done.returncode


if __name__ == "__main__":
    sys.exit(main())
