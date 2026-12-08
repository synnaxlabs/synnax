// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { spawnSync } from "node:child_process";
import os from "node:os";
import { setTimeout as sleep } from "node:timers/promises";

/** What the driver reads from the host before and after each pass. */
export interface HostState {
  /** The one-minute load average on macOS, or the processor percent on Windows. */
  load: number;
  /** True when a CI job ran on the host at the read. */
  ci: boolean;
  /** The five busiest processes, on Windows only. */
  busiest: string[];
}

export interface Host {
  name: string;
  /**
   * Waits until the host is quiet enough to start a pass.
   * @throws {Error} if the host must not run a bench now.
   */
  settle: () => Promise<void>;
  read: () => HostState;
  /** @returns why the pass must be dropped, or null to keep it. */
  check: (before: HostState, after: HostState) => string | null;
}

const POLL_MS = 30_000;
const QUIET_MS = 60_000;

const ciRunning = (): boolean =>
  spawnSync("pgrep", ["-x", "Runner.Worker"], { stdio: "ignore" }).status === 0;

// server-3 runs GitHub Actions jobs, each in a Runner.Worker process. A pass starts
// only after no job has run for a minute, and a pass that a job overlapped is dropped.
const createMacOS = (): Host => {
  let lastCI = Date.now();
  const maxLoad = os.availableParallelism();
  return {
    name: `${os.hostname()} (macOS)`,
    settle: async () => {
      while (true) {
        if (ciRunning()) lastCI = Date.now();
        if (Date.now() - lastCI >= QUIET_MS) return;
        await sleep(POLL_MS);
      }
    },
    read: () => ({ load: os.loadavg()[0], ci: ciRunning(), busiest: [] }),
    check: (before, after) => {
      if (before.ci || after.ci) return "a CI job ran";
      const load = Math.max(before.load, after.load);
      if (load > maxLoad) return `load ${load.toFixed(1)} above ${maxLoad}`;
      return null;
    },
  };
};

const powershell = (command: string): string => {
  const result = spawnSync("powershell.exe", ["-NoProfile", "-Command", command], {
    encoding: "utf8",
  });
  if (result.status !== 0) throw new Error(`powershell failed: ${result.stderr}`);
  return result.stdout.trim();
};

const CI_START_HOUR = 6;
const CI_END_HOUR = 14;
const SATURDAY = 6;

// The station runs hardware CI from 06:00 to 14:00 UTC and on Saturdays.
const insideCIWindow = (now: Date): boolean =>
  now.getUTCDay() === SATURDAY ||
  (now.getUTCHours() >= CI_START_HOUR && now.getUTCHours() < CI_END_HOUR);

const createWindows = (maxLoad: number): Host => ({
  name: `${os.hostname()} (Windows)`,
  settle: async () => {
    if (insideCIWindow(new Date()))
      throw new Error("the station runs CI now: 06:00 to 14:00 UTC, and Saturdays");
  },
  read: () => ({
    load: Number(
      powershell(
        "(Get-CimInstance Win32_Processor | Measure-Object LoadPercentage -Average).Average",
      ),
    ),
    ci: insideCIWindow(new Date()),
    // Ranked by busy percent now, not CPU seconds since start, so a build that just
    // started ranks above an old service.
    busiest: powershell(
      "Get-CimInstance Win32_PerfFormattedData_PerfProc_Process | " +
        "Where-Object { $_.Name -notin '_Total', 'Idle' } | " +
        "Sort-Object PercentProcessorTime -Descending | " +
        "Select-Object -First 5 -ExpandProperty Name",
    ).split(/\r?\n/),
  }),
  check: (before, after) => {
    if (after.ci) return "the station's CI window began";
    const load = Math.max(before.load, after.load);
    if (load > maxLoad) return `processor at ${load}%, above ${maxLoad}%`;
    return null;
  },
});

/**
 * @param maxLoad - The processor percent above which a pass on Windows is dropped.
 * @throws {Error} if the bench has no host checks for this platform.
 */
export const createHost = (maxLoad: number): Host => {
  if (process.platform === "darwin") return createMacOS();
  if (process.platform === "win32") return createWindows(maxLoad);
  throw new Error(`the bench has no host checks for ${process.platform}`);
};
