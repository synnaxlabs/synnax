// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { emit } from "@tauri-apps/api/event";
import { waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Core } from "@/app/analytics/core";
import {
  clearSupervisor,
  type History,
  mockSupervisor,
  type Status,
} from "@/feature/embedded/testutil";
import type { Analytics } from "@/platform/analytics";
import { createTestSink } from "@/platform/analytics/testutil";

const FAILED: Status = {
  state: "failed",
  reason: "failed_to_start",
  message: "failed to start",
};

const NEVER_STARTED: History = {
  starts: 0,
  exits: 3,
  failures: 1,
  readies: 0,
  readyAt: null,
  timeToReadyMs: null,
  lastExit: {
    reason: "failed_to_start",
    message: "failed to start",
    uptimeSeconds: 0,
    exitCode: null,
    frames: [],
  },
  waits: 0,
  lastWaitMs: null,
};

const EXITED_AFTER_READY: History = {
  starts: 1,
  exits: 1,
  failures: 0,
  readies: 1,
  readyAt: null,
  timeToReadyMs: 300,
  lastExit: {
    reason: "crashed",
    message: "exited with 3",
    uptimeSeconds: 1,
    exitCode: 3,
    frames: [],
  },
  waits: 0,
  lastWaitMs: null,
};

const followCore = async (initial: History) => {
  let history = initial;
  const sink = createTestSink();
  const supervisor = mockSupervisor(() => FAILED, {
    supervisor_history: () => history,
  });
  await Core.follow(sink);
  const reads = (): number =>
    supervisor.commands.mock.calls.filter(([cmd]) => cmd === "supervisor_history")
      .length;
  return {
    sink,
    captured: (event: Parameters<Analytics.Sink["capture"]>[0]) =>
      sink.capture.mock.calls.filter(([name]) => name === event),
    names: () => sink.capture.mock.calls.map(([name]) => name),
    /** Delivers a status change and waits until the app has read the next history. */
    change: async (next: History): Promise<void> => {
      const before = reads();
      history = next;
      await emit("supervisor://status", FAILED);
      await waitFor(() => expect(reads()).toBe(before + 1));
    },
  };
};

describe("Core.follow", () => {
  afterEach(clearSupervisor);

  it("should report a give-up on a Core that never started", async () => {
    const { captured } = await followCore(NEVER_STARTED);
    expect(captured("core_restart_exhausted")).toEqual([
      ["core_restart_exhausted", { reason: "failed_to_start", exit_code: null }],
    ]);
  });

  it("should report the exit code of a Core that exited on its own", async () => {
    const { captured } = await followCore(EXITED_AFTER_READY);
    expect(captured("core_exited")).toEqual([
      ["core_exited", { reason: "crashed", uptime_seconds: 1, exit_code: 3 }],
    ]);
  });

  it("should report what crashed the Core, grouped by its first Synnax call", async () => {
    const frames = [
      { function: "runtime.mapassign", file: "runtime/map.go", line: 10 },
      {
        function: "github.com/synnaxlabs/x/store.(*Store).Set",
        file: "x/store/store.go",
        line: 20,
      },
      { function: "github.com/synnaxlabs/core.main", file: "core/main.go", line: 5 },
    ];
    const message = "fatal error: concurrent map writes";
    const { sink } = await followCore({
      ...EXITED_AFTER_READY,
      lastExit: { ...EXITED_AFTER_READY.lastExit!, message, frames },
    });
    expect(sink.exception).toHaveBeenCalledOnce();
    const [{ error, ...rest }] = sink.exception.mock.calls[0];
    expect(error).toEqual(expect.objectContaining({ name: "CoreCrash", message }));
    expect(rest).toEqual({
      goStack: frames.map((frame, i) => ({ ...frame, inApp: i > 0 })),
      fingerprint: "core-crashed:github.com/synnaxlabs/x/store.(*Store).Set",
    });
  });

  it("should group a crash with no Synnax call by its message", async () => {
    const { sink } = await followCore(EXITED_AFTER_READY);
    expect(sink.exception).toHaveBeenCalledWith({
      error: expect.objectContaining({ message: "exited with 3" }),
      goStack: [],
      fingerprint: undefined,
    });
  });

  it("should not report an exit that was not a crash as an exception", async () => {
    const { sink } = await followCore(NEVER_STARTED);
    expect(sink.exception).not.toHaveBeenCalled();
  });

  it("should report each wait for the data directory exactly once", async () => {
    const waited = { ...EXITED_AFTER_READY, waits: 1, lastWaitMs: 28_000 };
    const { captured, change } = await followCore(waited);
    await change(waited);
    // Reports finish in order, so once the second wait lands the rest have too.
    await change({ ...waited, waits: 2, lastWaitMs: 4_000 });
    await waitFor(() => expect(captured("core_waited")).toHaveLength(2));
    expect(captured("core_waited")).toEqual([
      ["core_waited", { wait_ms: 28_000 }],
      ["core_waited", { wait_ms: 4_000 }],
    ]);
  });

  it("should report a wait that timed out before its give-up", async () => {
    const { names } = await followCore({
      ...NEVER_STARTED,
      exits: 1,
      lastExit: {
        reason: "locked",
        message: "the data directory stayed locked for 60s",
        uptimeSeconds: 0,
        exitCode: 75,
        frames: [],
      },
      waits: 1,
      lastWaitMs: 60_000,
    });
    expect(names()).toEqual(["core_waited", "core_exited", "core_restart_exhausted"]);
  });

  it("should report each give-up exactly once", async () => {
    const { captured, change } = await followCore(NEVER_STARTED);
    await change(NEVER_STARTED);
    const second = { ...NEVER_STARTED, exits: 6, failures: 2 };
    await change(second);
    await change(second);
    // Reports finish in order, so once the third give-up lands the rest have too.
    await change({ ...NEVER_STARTED, exits: 9, failures: 3 });
    await waitFor(() => expect(captured("core_restart_exhausted")).toHaveLength(3));
  });

  it("should report a Core that became ready and exited before the history read", async () => {
    const { captured } = await followCore(EXITED_AFTER_READY);
    expect(captured("core_ready")).toEqual([
      ["core_ready", { time_to_ready_ms: 300, starts: 1 }],
    ]);
  });

  it("should report each ready Core exactly once", async () => {
    const { captured, change } = await followCore(EXITED_AFTER_READY);
    await change(EXITED_AFTER_READY);
    // Reports finish in order, so once the second ready lands the rest have too.
    await change({ ...EXITED_AFTER_READY, starts: 2, readies: 2, timeToReadyMs: 200 });
    await waitFor(() => expect(captured("core_ready")).toHaveLength(2));
    expect(captured("core_ready")[1]).toEqual([
      "core_ready",
      { time_to_ready_ms: 200, starts: 2 },
    ]);
  });
});
