// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { id, sleep, type timer, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { DisconnectedError } from "@/index";
import { rack } from "@/rack";
import { status } from "@/status";
import type { task } from "@/task";
import {
  type MismatchFinder,
  type RackOf,
  StartHolds,
  StartSupersededError,
  type StatusOpener,
} from "@/task/hold";

const RACK = 65537;
const rackOf: RackOf = () => RACK;

type State = "starting" | "running" | "failing" | "down";

const VARIANTS: Record<State, status.Variant> = {
  starting: "loading",
  running: "success",
  failing: "error",
  down: "warning",
};

const createRackStatus = (state: State, key: rack.Key = RACK): status.Status =>
  status.create<typeof rack.statusDetailsZ>({
    owner: rack.resourceID(key),
    name: "Rack Status",
    variant: VARIANTS[state],
    message: state,
    details: { running: state !== "starting" && state !== "down" },
  });

const createCommand = (key: task.Key, type: string = "start"): task.Command => ({
  key: id.create(),
  task: key,
  type,
  configHash: "",
  args: {},
  pinned: false,
});

/** Creates holds whose clock, timer, and statuses only move when a spec moves them. */
const createHolds = (state?: State) => {
  let now = TimeSpan.ZERO;
  let current = state;
  const timers: { at: TimeSpan; expire: () => void }[] = [];
  const open = new Set<Parameters<StatusOpener>[0]>();
  const startTimer: timer.Start = (span) => {
    const { promise, resolve } = Promise.withResolvers<void>();
    const entry = { at: now.add(span), expire: resolve };
    timers.push(entry);
    return {
      expired: promise,
      cancel: () => {
        if (timers.includes(entry)) timers.splice(timers.indexOf(entry), 1);
      },
    };
  };
  const shown = new Set<string>();
  const closing = new AbortController();
  const retrieveOwned = vi.fn(async () =>
    current == null ? [] : [createRackStatus(current)],
  );
  const findMismatch = vi.fn<MismatchFinder>(async () => undefined);
  const holds = new StartHolds({
    openStatuses: async (handlers) => {
      open.add(handlers);
      return () => open.delete(handlers);
    },
    retrieveOwned,
    findMismatch,
    show: (key) => {
      shown.add(key);
      return () => shown.delete(key);
    },
    isLive: () => true,
    closing: closing.signal,
    timer: startTimer,
    now: () => now,
  });
  return {
    holds,
    timers,
    open,
    shown,
    closing,
    retrieveOwned,
    findMismatch,
    advance: (span: TimeSpan) => {
      now = now.add(span);
      for (const t of timers.filter((t) => !t.at.greaterThan(now))) t.expire();
    },
    set: (next: State, key?: rack.Key) => {
      current = next;
      for (const { onStatus } of open) onStatus(createRackStatus(next, key));
    },
    drop: (error: Error) => {
      for (const { onError } of open) onError(error);
    },
  };
};

/** Holds a start of the task, and returns the wait for its Driver. */
const holdStart = async (h: ReturnType<typeof createHolds>, timeout?: TimeSpan) => {
  const cmd = createCommand("a");
  const call = h.holds.begin([cmd], rackOf, timeout);
  expect(await call.findStarting()).toEqual([RACK]);
  let ended = false;
  const wait = call.untilRunning(RACK).finally(() => {
    ended = true;
  });
  // Handled here so a spec can await it later.
  wait.catch(() => {});
  await expect.poll(() => h.open.size).toBe(1);
  return { cmd, call, wait, hasEnded: () => ended };
};

describe("StartHolds", () => {
  it.each(["running", "failing", "down", undefined] as const)(
    "should not hold a start when the state of the Driver is %s",
    async (state) => {
      const h = createHolds(state);
      const cmd = createCommand("a");
      const call = h.holds.begin([cmd], rackOf);
      expect(await call.findStarting()).toEqual([]);
      expect(call.waitsFor(cmd)).toBeUndefined();
      expect(h.shown.size).toBe(0);
      expect(h.timers).toHaveLength(0);
      expect(h.retrieveOwned).toHaveBeenCalledOnce();
    },
  );

  it.each([
    ["a stop", createCommand("a", "stop"), rackOf],
    ["a start of a task with no rack", createCommand("a"), () => 0],
    [
      "a start of a task that the client does not know",
      createCommand("a"),
      () => undefined,
    ],
  ])("should read no status for %s", async (_, cmd, racks: RackOf) => {
    const h = createHolds("starting");
    const call = h.holds.begin([cmd], racks);
    expect(await call.findStarting()).toEqual([]);
    expect(h.retrieveOwned).not.toHaveBeenCalled();
  });

  it.each(["running", "failing"] as const)(
    "should end the hold once the Driver is %s",
    async (state) => {
      const h = createHolds("starting");
      const { cmd, call, wait } = await holdStart(h);
      expect(h.shown).toEqual(new Set(["a"]));
      h.set(state);
      await wait;
      expect(call.take([cmd])).toEqual([cmd]);
      expect(h.timers).toHaveLength(0);
      expect(h.open.size).toBe(0);
    },
  );

  it("should end the hold of a Driver that starts before the statuses open", async () => {
    const h = createHolds("starting");
    const call = h.holds.begin([createCommand("a")], rackOf);
    await call.findStarting();
    h.set("running");
    await expect(call.untilRunning(RACK)).resolves.toBeUndefined();
  });

  it("should hold through a stop of the Driver and the status of another rack", async () => {
    const h = createHolds("starting");
    const { wait, hasEnded } = await holdStart(h);
    h.set("down");
    h.set("running", RACK + 1);
    await sleep.sleep(TimeSpan.milliseconds(1));
    expect(hasEnded()).toBe(false);
    h.set("running");
    await wait;
  });

  it("should end the hold with the error of a Driver on another minor", async () => {
    const h = createHolds("starting");
    const mismatch = new Error("Driver 0.62.1 cannot work with Core 0.63.0");
    h.findMismatch.mockResolvedValue(mismatch);
    const { wait } = await holdStart(h);
    h.set("running");
    await expect(wait).rejects.toBe(mismatch);
    expect(h.findMismatch).toHaveBeenCalledExactlyOnceWith(RACK);
    expect(h.timers).toHaveLength(0);
    expect(h.open.size).toBe(0);
  });

  it("should compare no versions until the Driver runs", async () => {
    const h = createHolds("starting");
    const { wait } = await holdStart(h);
    h.set("down");
    expect(h.findMismatch).not.toHaveBeenCalled();
    h.set("running");
    await wait;
  });

  it("should count the limit from the call", async () => {
    const h = createHolds("starting");
    const call = h.holds.begin([createCommand("a")], rackOf);
    h.advance(TimeSpan.seconds(2));
    await call.findStarting();
    const wait = call.untilRunning(RACK);
    expect(h.timers.map(({ at }) => at)).toEqual([TimeSpan.seconds(5)]);
    h.advance(TimeSpan.seconds(3));
    await expect(wait).rejects.toThrow(
      "The Driver did not start within 5s, so the start was not sent. " +
        "Start the task again.",
    );
    call.end();
    expect(h.shown.size).toBe(0);
    expect(h.open.size).toBe(0);
  });

  it("should not send a start whose write is ready after the limit", async () => {
    const h = createHolds("starting");
    const { cmd, call, wait } = await holdStart(h);
    h.advance(TimeSpan.seconds(4));
    h.set("running");
    await wait;
    h.advance(TimeSpan.seconds(2));
    expect(() => call.take([cmd])).toThrow("Start the task again.");
    call.end();
    expect(h.shown.size).toBe(0);
  });

  it("should end the hold at a timeout below the limit", async () => {
    const h = createHolds("starting");
    const { wait } = await holdStart(h, TimeSpan.seconds(1));
    h.advance(TimeSpan.seconds(1));
    await expect(wait).rejects.toThrow("did not start within 1s");
  });

  it.each(["start", "stop"])(
    "should drop the held start for a newer %s of the task",
    async (type) => {
      const h = createHolds("starting");
      const { cmd, call, wait } = await holdStart(h);
      h.holds.begin([createCommand("a", type)], rackOf);
      await wait;
      expect(call.take([cmd])).toEqual([]);
      expect(() => call.throwIfDropped()).toThrow(StartSupersededError);
      expect(h.shown.size).toBe(0);
    },
  );

  it("should drop the held start for a newer tare only once it is written", async () => {
    const h = createHolds("starting");
    const { cmd, call, wait, hasEnded } = await holdStart(h);
    const tare = createCommand("a", "tare");
    const newer = h.holds.begin([tare], rackOf);
    await sleep.sleep(TimeSpan.milliseconds(1));
    expect(hasEnded()).toBe(false);
    newer.take([tare]);
    await wait;
    expect(call.take([cmd])).toEqual([]);
    expect(() => call.throwIfDropped()).toThrow(StartSupersededError);
  });

  it("should keep a held start that is newer than a tare", async () => {
    const h = createHolds("starting");
    const tare = createCommand("a", "tare");
    const older = h.holds.begin([tare], rackOf);
    const { call } = await holdStart(h);
    older.take([tare]);
    expect(() => call.throwIfDropped()).not.toThrow();
  });

  it("should keep a start for a running Driver through a newer tare", async () => {
    const h = createHolds("running");
    const cmd = createCommand("a");
    const tare = createCommand("a", "tare");
    const call = h.holds.begin([cmd], rackOf);
    await call.findStarting();
    h.holds.begin([tare], rackOf).take([tare]);
    expect(call.take([cmd])).toEqual([cmd]);
  });

  describe.each(["starting", "running"] as const)(
    "a start replaced while its Driver is %s",
    (state) => {
      it.each(["start", "stop"])(
        "should not be sent when a %s arrives during the read of the status",
        async (type) => {
          const h = createHolds(state);
          const cmd = createCommand("a");
          const call = h.holds.begin([cmd], rackOf);
          const found = call.findStarting();
          h.holds.begin([createCommand("a", type)], rackOf);
          expect(await found).toEqual([]);
          expect(h.shown.size).toBe(0);
          expect(call.take([cmd])).toEqual([]);
          expect(() => call.throwIfDropped()).toThrow(StartSupersededError);
        },
      );
    },
  );

  it.each([
    ["on a running Driver", "running", rackOf],
    ["of a task with no known rack", undefined, () => undefined],
  ] as const)(
    "should not send a start %s that a stop replaces before the write",
    async (_, state, racks) => {
      const h = createHolds(state);
      const cmd = createCommand("a");
      const call = h.holds.begin([cmd], racks);
      await call.findStarting();
      h.holds.begin([createCommand("a", "stop")], racks);
      expect(call.take([cmd])).toEqual([]);
      expect(() => call.throwIfDropped()).toThrow(StartSupersededError);
    },
  );

  it("should not send a start that a stop replaces ahead of a tare in its call", async () => {
    const h = createHolds("running");
    const cmds = [createCommand("a"), createCommand("a", "tare")];
    const call = h.holds.begin(cmds, rackOf);
    await call.findStarting();
    h.holds.begin([createCommand("a", "stop")], rackOf);
    expect(call.take(cmds)).toEqual([cmds[1]]);
  });

  it("should keep the held start through a command for another task", async () => {
    const h = createHolds("starting");
    const { cmd, call, wait } = await holdStart(h);
    h.holds.begin([createCommand("b", "stop")], rackOf);
    h.set("running");
    await wait;
    expect(call.take([cmd])).toEqual([cmd]);
  });

  it("should drop the held start for a command of another client", async () => {
    const h = createHolds("starting");
    const { call, wait } = await holdStart(h);
    h.holds.onCommand(createCommand("a", "stop"));
    await wait;
    expect(() => call.throwIfDropped()).toThrow(StartSupersededError);
  });

  it("should keep the held start through the echo of an older command", async () => {
    const h = createHolds("starting");
    const stop = createCommand("a", "stop");
    h.holds.begin([stop], rackOf).take([stop]);
    const { call } = await holdStart(h);
    h.holds.onCommand(stop);
    expect(() => call.throwIfDropped()).not.toThrow();
  });

  it("should not drop a start once it is written", async () => {
    const h = createHolds("starting");
    const { cmd, call, wait } = await holdStart(h);
    h.set("running");
    await wait;
    call.take([cmd]);
    h.holds.begin([createCommand("a", "stop")], rackOf);
    expect(() => call.throwIfDropped()).not.toThrow();
  });

  it("should drop a start that a newer command replaces after the Driver runs", async () => {
    const h = createHolds("starting");
    const { cmd, call, wait } = await holdStart(h);
    h.set("running");
    await wait;
    h.holds.begin([createCommand("a", "stop")], rackOf);
    expect(call.take([cmd])).toEqual([]);
  });

  it("should hold only the last command of a task in a call", async () => {
    const h = createHolds("starting");
    const [first, last] = [createCommand("a"), createCommand("a")];
    const [start, stop] = [createCommand("b"), createCommand("b", "stop")];
    const call = h.holds.begin([first, last, start, stop], rackOf);
    await call.findStarting();
    expect([first, last, start, stop].map((c) => call.waitsFor(c))).toEqual([
      undefined,
      RACK,
      undefined,
      undefined,
    ]);
  });

  it("should drop the held start once the client closes", async () => {
    const h = createHolds("starting");
    const { cmd, call, wait } = await holdStart(h);
    h.closing.abort();
    await wait;
    expect(call.take([cmd])).toEqual([]);
    expect(() => call.throwIfDropped()).toThrow(DisconnectedError);
  });

  it("should end the hold when the connection drops", async () => {
    const h = createHolds("starting");
    const { wait } = await holdStart(h);
    h.drop(new DisconnectedError("dropped"));
    await expect(wait).rejects.toThrow(DisconnectedError);
  });

  it("should show the wait of a written start until its next status", async () => {
    const h = createHolds("starting");
    const { cmd, call, wait } = await holdStart(h);
    h.set("running");
    await wait;
    call.onWritten(call.take([cmd]));
    call.end();
    expect(h.shown).toEqual(new Set(["a"]));
  });
});
