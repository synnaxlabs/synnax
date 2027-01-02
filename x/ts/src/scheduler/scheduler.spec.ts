// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { scheduler } from "@/scheduler";
import { TimeSpan } from "@/telem";

describe("scheduler", () => {
  describe("nextMicrotask", () => {
    it("should return a resolved promise", async () => {
      const result = scheduler.nextMicrotask();
      expect(result).toBeInstanceOf(Promise);
      await expect(result).resolves.toBeUndefined();
    });

    it("should flush microtasks before continuing", async () => {
      const order: number[] = [];
      void Promise.resolve().then(() => order.push(1));
      void Promise.resolve().then(() => order.push(2));
      await scheduler.nextMicrotask();
      expect(order).toEqual([1, 2]);
    });

    it("should resolve immediately without waiting for macrotasks", async () => {
      const order: number[] = [];
      setTimeout(() => order.push(1), 0);
      await scheduler.nextMicrotask();
      expect(order).toEqual([]);
    });
  });

  describe("Slicer", () => {
    it("should not pause before the budget is used", () => {
      expect(new scheduler.Slicer(TimeSpan.minutes(1)).pause()).toBeUndefined();
    });

    it("should run other tasks during a pause", async () => {
      const slicer = new scheduler.Slicer(0);
      const ran = vi.fn();
      const { port1, port2 } = new MessageChannel();
      port1.onmessage = ran;
      port2.postMessage(null);
      await slicer.pause();
      expect(ran).toHaveBeenCalledOnce();
      port1.close();
    });

    it("should start a new budget after a pause", async () => {
      vi.useFakeTimers({ toFake: ["performance"] });
      const slicer = new scheduler.Slicer(TimeSpan.milliseconds(10));
      expect(slicer.pause()).toBeUndefined();
      vi.advanceTimersByTime(10);
      const pause = slicer.pause();
      expect(pause).toBeInstanceOf(Promise);
      await pause;
      expect(slicer.pause()).toBeUndefined();
    });
  });

  describe("nextTask", () => {
    it("should return a promise", async () => {
      const result = scheduler.nextTask();
      expect(result).toBeInstanceOf(Promise);
      await expect(result).resolves.toBeUndefined();
    });

    it("should flush macrotasks from setTimeout", async () => {
      const order: number[] = [];
      setTimeout(() => order.push(1), 0);
      setTimeout(() => order.push(2), 0);
      await scheduler.nextTask();
      expect(order).toEqual([1, 2]);
    });

    it("should execute after microtasks", async () => {
      const order: string[] = [];
      void Promise.resolve().then(() => order.push("micro"));
      setTimeout(() => order.push("macro"), 0);
      await scheduler.nextTask();
      expect(order).toEqual(["micro", "macro"]);
    });

    it("should handle nested flushes", async () => {
      const order: number[] = [];
      setTimeout(() => order.push(1), 0);
      await scheduler.nextTask();
      setTimeout(() => order.push(2), 0);
      await scheduler.nextTask();
      expect(order).toEqual([1, 2]);
    });
  });

  describe("flush order", () => {
    it("should flush microtasks before macrotasks", async () => {
      const order: string[] = [];
      setTimeout(() => order.push("macro"), 0);
      void Promise.resolve().then(() => order.push("micro"));
      await scheduler.nextMicrotask();
      expect(order).toEqual(["micro"]);
      await scheduler.nextTask();
      expect(order).toEqual(["micro", "macro"]);
    });
  });

  describe("nextFrame", () => {
    afterEach(() => {
      vi.unstubAllGlobals();
    });

    it("should resolve only once the next animation frame runs", async () => {
      const frames: FrameRequestCallback[] = [];
      vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) =>
        frames.push(cb),
      );
      let resolved = false;
      const frame = scheduler.nextFrame().then(() => (resolved = true));
      await scheduler.nextTask();
      expect(resolved).toBe(false);
      expect(frames).toHaveLength(1);
      frames[0]?.(0);
      await frame;
      expect(resolved).toBe(true);
    });
  });

  describe("throttleToFrame", () => {
    let frames: Map<number, FrameRequestCallback>;

    beforeEach(() => {
      frames = new Map();
      let next = 0;
      vi.stubGlobal("requestAnimationFrame", (cb: FrameRequestCallback) => {
        frames.set(++next, cb);
        return next;
      });
      vi.stubGlobal("cancelAnimationFrame", (handle: number) => frames.delete(handle));
    });

    afterEach(() => {
      vi.unstubAllGlobals();
    });

    const runFrame = (): void => {
      const callbacks = [...frames.values()];
      frames.clear();
      for (const cb of callbacks) cb(0);
    };

    it("should call once in the frame, with the latest arguments", () => {
      const func = vi.fn();
      const throttled = scheduler.throttleToFrame(func);
      for (let i = 1; i <= 10; i++) throttled(i);
      expect(func).not.toHaveBeenCalled();
      runFrame();
      expect(func.mock.calls).toEqual([[10]]);
      runFrame();
      expect(func).toHaveBeenCalledOnce();
    });

    it("should call again in a later frame", () => {
      const func = vi.fn();
      const throttled = scheduler.throttleToFrame(func);
      throttled(1);
      runFrame();
      throttled(2);
      runFrame();
      expect(func.mock.calls).toEqual([[1], [2]]);
    });

    it("should make a pending call at once on a flush", () => {
      const func = vi.fn();
      const throttled = scheduler.throttleToFrame(func);
      throttled(1);
      throttled(2);
      throttled.flush();
      expect(func.mock.calls).toEqual([[2]]);
      runFrame();
      expect(func).toHaveBeenCalledOnce();
    });

    it("should do nothing on a flush with no pending call", () => {
      const func = vi.fn();
      scheduler.throttleToFrame(func).flush();
      expect(func).not.toHaveBeenCalled();
    });

    it("should drop a pending call on a cancel", () => {
      const func = vi.fn();
      const throttled = scheduler.throttleToFrame(func);
      throttled(1);
      throttled.cancel();
      runFrame();
      throttled.flush();
      expect(func).not.toHaveBeenCalled();
      expect(frames.size).toBe(0);
    });

    describe("leading", () => {
      it("should call at once after a frame with no call", () => {
        const func = vi.fn();
        const throttled = scheduler.throttleToFrame(func, { leading: true });
        throttled(1);
        expect(func.mock.calls).toEqual([[1]]);
        runFrame();
        runFrame();
        throttled(2);
        expect(func.mock.calls).toEqual([[1], [2]]);
      });

      it("should join the calls after the first into one call in the frame", () => {
        const func = vi.fn();
        const throttled = scheduler.throttleToFrame(func, { leading: true });
        for (let i = 1; i <= 10; i++) throttled(i);
        expect(func.mock.calls).toEqual([[1]]);
        runFrame();
        expect(func.mock.calls).toEqual([[1], [10]]);
      });

      it("should wait for the frame after a frame that called", () => {
        const func = vi.fn();
        const throttled = scheduler.throttleToFrame(func, { leading: true });
        throttled(1);
        throttled(2);
        runFrame();
        throttled(3);
        expect(func.mock.calls).toEqual([[1], [2]]);
        runFrame();
        expect(func.mock.calls).toEqual([[1], [2], [3]]);
      });

      it("should call at once after a flush", () => {
        const func = vi.fn();
        const throttled = scheduler.throttleToFrame(func, { leading: true });
        throttled(1);
        throttled(2);
        throttled.flush();
        throttled(3);
        expect(func.mock.calls).toEqual([[1], [2], [3]]);
      });

      it("should call at once after a cancel", () => {
        const func = vi.fn();
        const throttled = scheduler.throttleToFrame(func, { leading: true });
        throttled(1);
        throttled(2);
        throttled.cancel();
        throttled(3);
        expect(func.mock.calls).toEqual([[1], [3]]);
      });
    });
  });
});
