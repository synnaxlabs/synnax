#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import os
import platform
from collections import deque
from collections.abc import Callable
from typing import Any

import matplotlib
import matplotlib.pyplot as plt
import numpy as np
from matplotlib.axes import Axes

import synnax as sy
from framework import resources
from tests.latency.latency import Latency
from x import get_cpu_cores, get_machine_info, get_memory_info

matplotlib.use("Agg")  # Use non-interactive backend


def _equals(channel: int, value: int) -> Callable[[sy.Controller], bool]:
    """Returns a condition that holds once the channel's value equals value."""
    return lambda c: bool(c[channel] == value)


_LIMITS = {"mean": 5, "median": 5, "std": 4, "p90": 8, "p95": 10, "p99": 15}
"""The most latency, in ms, of each statistic of the Driver and of the loop-back."""


def _title(label: str) -> str:
    return "Loop-back" if label == "Loop" else label


def _plot_jitter(ax: Axes, stats: dict[str, Any], label: str, color: str) -> None:
    """Plots the jitter of label over time, with its average."""
    ax.plot(
        stats["jitter"], label=f"{label} Jitter", color=color, alpha=0.6, linewidth=0.5
    )
    ax.axhline(
        y=stats["avg_jitter"],
        color=color,
        linestyle="--",
        label=f"{label} Avg: {stats['avg_jitter']:.2f}ms",
    )
    ax.set_title(f"{_title(label)} Latency Jitter Over Time")
    ax.set_xlabel("Sample Number")
    ax.set_ylabel("Jitter (ms)")
    ax.grid(True, alpha=0.3)
    ax.legend()


def _plot_histogram(
    ax: Axes, latencies_ms: np.ndarray, stats: dict[str, Any], label: str, color: str
) -> None:
    """Plots the distribution of the latencies of label, with their mean and median."""
    ax.hist(latencies_ms, bins=50, alpha=0.7, color=color, edgecolor="black")
    ax.axvline(
        x=stats["mean"],
        color="orange",
        linestyle=":",
        label=f"Mean: {stats['mean']:.2f}ms",
    )
    ax.axvline(
        x=stats["median"],
        color="green",
        linestyle="--",
        label=f"Median: {stats['median']:.2f}ms",
    )
    ax.set_title(f"{_title(label)} Latency Distribution")
    ax.set_xlabel("Latency (ms)")
    ax.set_ylabel("Frequency")
    ax.set_xlim(left=0)
    ax.legend()
    ax.grid(True, alpha=0.3)


def _state_latencies_ms(
    sent: np.ndarray, commands: np.ndarray, times: np.ndarray, states: np.ndarray
) -> np.ndarray:
    """Returns the milliseconds from each command, sent at the same position of sent, to
    the stamp of the first later state that equals it.

    :raises AssertionError: If no later state equals a command.
    """
    latencies: list[float] = []
    for at, command in zip(sent, commands, strict=True):
        first = np.searchsorted(times, at)
        matches = np.flatnonzero(states[first:] == command)
        if len(matches) == 0:
            raise AssertionError(
                f"No state after {sy.Timestamp(int(at))} equals {command}"
            )
        latencies.append((times[first + matches[0]] - at) / 1e6)
    return np.array(latencies)


class DriverNIDigitalWrite(Latency):
    """
    Send a command to an NI DO (Write) channel and measure the latency between the
    core and loop-back (python) timestamp.
    """

    @classmethod
    def resources(cls) -> frozenset[str]:
        return super().resources() | {resources.NI}

    def setup(self) -> None:
        if platform.system().lower() != "windows":
            self.skip("Windows NI-DAQmx drivers required")
        super().setup()

    def run(self) -> None:
        client = self.client

        sent_times: deque[sy.Timestamp] = deque()
        commands: deque[int] = deque()
        latencies_loop: deque[float] = deque()

        self.log("Searching for NI DO device: SYMod1")
        # Sim device must be set up in NI MAX
        dev = client.ni.devices.retrieve(alias="SYMod1", one=True)
        self.log(f"Found NI DO device: {dev.key}")

        self.log("Creating Channels")

        do_1_cmd = client.channels.create(
            name="do_1_cmd",
            data_type=sy.DataType.UINT8,
            retrieve_if_name_exists=True,
        )

        do_1_state = client.channels.create(
            name="do_1_state",
            data_type=sy.DataType.UINT8,
            retrieve_if_name_exists=True,
        )

        self.log("Creating Task")
        tsk = sy.ni.DigitalWriteTask(
            name="Basic Digital Write",
            state_rate=sy.Rate.HZ * 2000,
            channels=[
                sy.ni.DOChannel(
                    device=dev.key,
                    cmd_channel=do_1_cmd.key,
                    state_channel=do_1_state.key,
                    port=0,
                    line=0,
                ),
            ],
        )
        tsk = client.tasks.configure(tsk)

        self.log("Running NI DO Task")
        with tsk.run():
            with client.control.acquire(
                name="NI Digital Write Latency Test",
                read=[do_1_state.key],
                write=[do_1_cmd.key],
                write_authorities=sy.Authority.ABSOLUTE,
            ) as ctrl:
                start_time = sy.Timestamp.now()
                cmd_state: bool = False

                self.log("Begin latency test")
                while (sy.Timestamp.now() - start_time) < sy.TimeSpan.SECOND * 3:
                    cmd_state = not cmd_state

                    ctrl[do_1_cmd.key] = int(cmd_state)
                    write_time = sy.Timestamp.now()

                    ctrl.wait_until(
                        _equals(do_1_state.key, int(cmd_state)),
                        timeout=1,
                    )
                    state_timestamp_loop = sy.Timestamp.now()

                    latency_loop = sy.TimeSpan(
                        state_timestamp_loop - write_time
                    ).milliseconds

                    sent_times.append(write_time)
                    commands.append(int(cmd_state))
                    latencies_loop.append(latency_loop)

                ctrl[do_1_cmd.key] = int(False)
                ctrl.wait_until(lambda c: c[do_1_state.key] == 0, timeout=1)

        self.log(f"Total samples: {len(commands)}")

        frame = client.read(
            sy.TimeRange(sent_times[0], sy.Timestamp.now()), [do_1_state.key]
        )
        latencies_core_ms = _state_latencies_ms(
            np.array(sent_times, dtype=np.int64),
            np.array(commands),
            frame.time(do_1_state.key).to_numpy().astype(np.int64),
            frame[do_1_state.key].to_numpy(),
        )
        latencies_loop_ms = np.array(latencies_loop)

        stats_core = self.calculate_stats(latencies_core_ms, name="Driver Latency")
        stats_loop = self.calculate_stats(
            latencies_loop_ms, name="Loop Latency (Python timestamp)"
        )

        self.log("Creating latency_benchmark range")
        latency_range = client.ranges.create(
            name="Latency Benchmark: NI DO Driver Loop-back",
            time_range=sy.TimeRange(sent_times[0], sent_times[-1]),
        )

        self.log("Adding metadata to range")
        machine_name = get_machine_info()
        memory_info = get_memory_info()
        cpu_cores = get_cpu_cores()

        latency_range.metadata.create(
            {
                "machine": machine_name,
                "memory": memory_info or "",
                "cpu_cores": f"{cpu_cores} cores",
                **{
                    f"{prefix}_{k}_ms": round(stats[k], 3)
                    for prefix, stats in (
                        ("driver", stats_core),
                        ("loopback", stats_loop),
                    )
                    for k in ("mean", "median", "std", "p90", "p95", "p99")
                },
            }
        )

        latency_core_ch = client.channels.create(
            name="latency_core",
            data_type=sy.DataType.FLOAT32,
            retrieve_if_name_exists=True,
        )
        latency_loop_ch = client.channels.create(
            name="latency_loopback",
            data_type=sy.DataType.FLOAT32,
            retrieve_if_name_exists=True,
        )

        # Write latency data to Synnax
        self.log("Writing latency data to Synnax")
        with client.open_writer(
            start=sent_times[0],
            channels=[latency_core_ch.key, latency_loop_ch.key],
        ) as writer:
            writer.write(
                {
                    "time": list(sent_times),
                    latency_core_ch.key: latencies_core_ms,
                    latency_loop_ch.key: latencies_loop_ms,
                }
            )

        self.plot_latencies(
            latencies_core_ms=latencies_core_ms,
            latencies_loop_ms=latencies_loop_ms,
            stats_core=stats_core,
            stats_loop=stats_loop,
        )

        self.check_results(stats_driver=stats_core, stats_loop=stats_loop)

    def calculate_stats(
        self, latencies_ms: np.ndarray, *, name: str
    ) -> dict[str, float]:
        """Calculate and print statistics for a latency dataset"""
        mean = np.mean(latencies_ms)
        median = np.median(latencies_ms)
        std = np.std(latencies_ms)
        min_lat = np.min(latencies_ms)
        max_lat = np.max(latencies_ms)
        p1 = np.percentile(latencies_ms, 1)
        p50 = np.percentile(latencies_ms, 50)
        p90 = np.percentile(latencies_ms, 90)
        p95 = np.percentile(latencies_ms, 95)
        p99 = np.percentile(latencies_ms, 99)
        peak_to_peak = max_lat - min_lat
        trimmed_peak_to_peak = p99 - p1
        jitter = np.abs(np.diff(latencies_ms))
        avg_jitter = np.mean(jitter)

        self.log(f"=== {name} ===")
        self.log(f"Mean: {mean:.2f} ms")
        self.log(f"Median: {median:.2f} ms")
        self.log(f"Std: {std:.2f} ms")
        self.log(f"Min: {min_lat:.2f} ms")
        self.log(f"Max: {max_lat:.2f} ms")
        self.log(f"P1: {p1:.2f} ms")
        self.log(f"P50: {p50:.2f} ms")
        self.log(f"P90: {p90:.2f} ms")
        self.log(f"P95: {p95:.2f} ms")
        self.log(f"P99: {p99:.2f} ms")
        self.log(f"Peak-to-peak: {peak_to_peak:.2f} ms")
        self.log(f"Trimmed peak-to-peak (P1-P99): {trimmed_peak_to_peak:.2f} ms")
        self.log(f"Avg jitter: {avg_jitter:.2f} ms")

        return {
            "mean": mean,
            "median": median,
            "std": std,
            "min": min_lat,
            "max": max_lat,
            "p1": p1,
            "p50": p50,
            "p90": p90,
            "p95": p95,
            "p99": p99,
            "peak_to_peak": peak_to_peak,
            "trimmed_peak_to_peak": trimmed_peak_to_peak,
            "jitter": jitter,
            "avg_jitter": avg_jitter,
        }

    def check_results(
        self, *, stats_driver: dict[str, float], stats_loop: dict[str, float]
    ) -> None:
        for label, stats in (("Driver", stats_driver), ("Loop", stats_loop)):
            for key, limit in _LIMITS.items():
                assert stats[key] <= limit, (
                    f"{label} {key} latency is greater than {limit} ms"
                )
            assert stats["trimmed_peak_to_peak"] < 10, (
                f"{label} trimmed peak-to-peak (P1-P99) latency is greater than 10 ms"
            )
            assert stats["avg_jitter"] < 4, f"{label} avg jitter is greater than 4 ms"

    def plot_latencies(
        self,
        *,
        latencies_core_ms: np.ndarray,
        latencies_loop_ms: np.ndarray,
        stats_core: dict[str, float],
        stats_loop: dict[str, float],
    ) -> None:
        fig = plt.figure(figsize=(10, 8))
        gs = fig.add_gridspec(3, 2, height_ratios=[2, 1, 1])

        # Plot 1: Core vs Loop Latency over time (spans both columns)
        ax1 = fig.add_subplot(gs[0, :])
        ax1.plot(
            latencies_core_ms,
            label="Core Latency (Core timestamp)",
            alpha=0.7,
            linewidth=0.5,
            color="blue",
        )
        ax1.plot(
            latencies_loop_ms,
            label="Loop-back Latency (Python timestamp)",
            alpha=0.7,
            linewidth=0.5,
            color="red",
        )
        ax1.axhline(
            y=stats_core["mean"],
            color="blue",
            linestyle="--",
            alpha=0.5,
            label=f"Core Mean: {stats_core['mean']:.2f}ms",
        )
        ax1.axhline(
            y=stats_loop["mean"],
            color="red",
            linestyle="--",
            alpha=0.5,
            label=f"Loop Mean: {stats_loop['mean']:.2f}ms",
        )
        ax1.set_title("NI Digital Output Latency Comparison Over Time")
        ax1.set_xlabel("Sample Number")
        ax1.set_ylabel("Latency (ms)")
        ax1.grid(True, alpha=0.3)
        ax1.legend()

        _plot_jitter(fig.add_subplot(gs[1, 0]), stats_core, "Core", "blue")
        _plot_jitter(fig.add_subplot(gs[1, 1]), stats_loop, "Loop", "red")
        _plot_histogram(
            fig.add_subplot(gs[2, 0]), latencies_core_ms, stats_core, "Core", "blue"
        )
        _plot_histogram(
            fig.add_subplot(gs[2, 1]), latencies_loop_ms, stats_loop, "Loop", "red"
        )

        machine_name = get_machine_info()
        memory_info = get_memory_info()
        cpu_cores = get_cpu_cores()

        machine_desc = f"Machine: {machine_name}"
        if cpu_cores:
            machine_desc += f", {cpu_cores} cores"
        if memory_info:
            machine_desc += f", {memory_info}"
        core_version = self.client.connectivity.state.node_version

        plt.suptitle(
            "NI Digital Output Latency Analysis - Core vs Loop-back",
            fontsize=14,
            y=0.98,
        )
        plt.figtext(
            0.5,
            0.92,
            f"{machine_desc} | Platform Version: {core_version}",
            fontsize=10,
            ha="center",
        )
        plt.tight_layout()
        plt.subplots_adjust(top=0.85)

        os.makedirs("tests/results", exist_ok=True)
        output_path = "tests/results/ni_do_latency_analysis.png"
        plt.savefig(output_path, dpi=300, bbox_inches="tight")
        self.log(f"Plot saved to: {os.path.abspath(output_path)}")
        plt.close(fig)
