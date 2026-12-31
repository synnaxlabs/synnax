// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type breaker, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";
import * as z from "zod";

import {
  Interrupted,
  lost,
  Timeout,
  type UnaryClient,
  unaryWithBreaker,
  Unreachable,
} from "@/index";

const NO_SLEEP: breaker.Config = { sleepFn: async () => {} };
const UNREACHABLE_MESSAGE = "server down";
const FATAL_MESSAGE = "malformed request";

const failingUnary = (error: Error): UnaryClient => ({
  send: vi.fn().mockRejectedValue(error),
  use: vi.fn(),
});

const send = async (client: UnaryClient): Promise<void> =>
  await client.send("check", undefined, z.void(), z.void());

describe("lost", () => {
  it("should hold the failures that leave the outcome unknown", () => {
    expect(lost(new Unreachable({ message: UNREACHABLE_MESSAGE }))).toBe(true);
    expect(lost(new Interrupted(FATAL_MESSAGE))).toBe(true);
    expect(lost(new Timeout(FATAL_MESSAGE))).toBe(true);
    expect(lost(new Error(FATAL_MESSAGE))).toBe(false);
  });
});

describe("unaryWithBreaker", () => {
  it("should retry an unreachable target until the retries run out", async () => {
    const unary = failingUnary(
      new Unreachable({ message: UNREACHABLE_MESSAGE, delivered: false }),
    );
    const onRetry = vi.fn<(error: Error) => void>();
    const client = unaryWithBreaker(unary, { ...NO_SLEEP, maxRetries: 2 }, onRetry);
    await expect(send(client)).rejects.toThrow(UNREACHABLE_MESSAGE);
    expect(unary.send).toHaveBeenCalledTimes(3);
    expect(onRetry).toHaveBeenCalledTimes(2);
    expect(Unreachable.matches(onRetry.mock.calls[0]?.[0].cause)).toBe(true);
  });

  it("should not announce a retry it will not make", async () => {
    const unary = failingUnary(
      new Unreachable({ message: UNREACHABLE_MESSAGE, delivered: false }),
    );
    const onRetry = vi.fn<(error: Error) => void>();
    const client = unaryWithBreaker(unary, { ...NO_SLEEP, maxRetries: 0 }, onRetry);
    await expect(send(client)).rejects.toThrow(UNREACHABLE_MESSAGE);
    expect(unary.send).toHaveBeenCalledTimes(1);
    expect(onRetry).not.toHaveBeenCalled();
  });

  it("should rethrow an error that is not an unreachable target", async () => {
    const unary = failingUnary(new Error(FATAL_MESSAGE));
    const onRetry = vi.fn<(error: Error) => void>();
    const client = unaryWithBreaker(unary, { ...NO_SLEEP, maxRetries: 2 }, onRetry);
    await expect(send(client)).rejects.toThrow(FATAL_MESSAGE);
    expect(unary.send).toHaveBeenCalledTimes(1);
    expect(onRetry).not.toHaveBeenCalled();
  });

  it("should not resend a request the target stopped while handling", async () => {
    const unary = failingUnary(new Interrupted(FATAL_MESSAGE));
    const onRetry = vi.fn<(error: Error) => void>();
    const client = unaryWithBreaker(unary, { ...NO_SLEEP, maxRetries: 2 }, onRetry);
    await expect(send(client)).rejects.toThrow(Interrupted);
    expect(unary.send).toHaveBeenCalledTimes(1);
    expect(onRetry).not.toHaveBeenCalled();
  });

  describe("replayable", () => {
    const delivered = new Unreachable({
      message: UNREACHABLE_MESSAGE,
      delivered: true,
    });
    const replayOnly =
      (allowed: string) =>
      (target: string): boolean =>
        target === allowed;

    it("should not resend a delivered request by default", async () => {
      const unary = failingUnary(delivered);
      const client = unaryWithBreaker(unary, { ...NO_SLEEP, maxRetries: 2 });
      await expect(send(client)).rejects.toThrow(UNREACHABLE_MESSAGE);
      expect(unary.send).toHaveBeenCalledTimes(1);
    });

    it("should not resend a delivered request it does not allow", async () => {
      const unary = failingUnary(delivered);
      const replayable = vi.fn(replayOnly("other"));
      const client = unaryWithBreaker(
        unary,
        { ...NO_SLEEP, maxRetries: 2 },
        vi.fn(),
        replayable,
      );
      await expect(send(client)).rejects.toThrow(UNREACHABLE_MESSAGE);
      expect(unary.send).toHaveBeenCalledTimes(1);
      expect(replayable).toHaveBeenCalledWith("check", delivered, undefined);
    });

    it.each([
      ["a delivered request", delivered],
      ["an interrupted request", new Interrupted(FATAL_MESSAGE)],
      ["a request that timed out", new Timeout(FATAL_MESSAGE)],
    ])("should resend %s that it allows", async (_, error) => {
      const unary = failingUnary(error);
      const client = unaryWithBreaker(
        unary,
        { ...NO_SLEEP, maxRetries: 2 },
        vi.fn(),
        replayOnly("check"),
      );
      await expect(send(client)).rejects.toThrow(error.message);
      expect(unary.send).toHaveBeenCalledTimes(3);
    });

    it("should resend another failure that it allows", async () => {
      const error = new Error(FATAL_MESSAGE);
      const unary = failingUnary(error);
      const replayable = vi.fn((_t: string, e: Error) => e === error);
      const client = unaryWithBreaker(
        unary,
        { ...NO_SLEEP, maxRetries: 2 },
        vi.fn(),
        replayable,
      );
      await expect(send(client)).rejects.toThrow(FATAL_MESSAGE);
      expect(unary.send).toHaveBeenCalledTimes(3);
    });

    it("should pass the params of the request", async () => {
      const unary = failingUnary(delivered);
      const replayable = vi.fn(() => false);
      const client = unaryWithBreaker(
        unary,
        { ...NO_SLEEP, maxRetries: 2 },
        vi.fn(),
        replayable,
      );
      await expect(
        client.send("check", undefined, z.void(), z.void(), { key: "value" }),
      ).rejects.toThrow(UNREACHABLE_MESSAGE);
      expect(replayable).toHaveBeenCalledWith("check", delivered, { key: "value" });
    });

    it("should back off on the injected clock between retries", async () => {
      const unary = failingUnary(delivered);
      const sleepFn = vi.fn(async (_: TimeSpan) => {});
      const client = unaryWithBreaker(
        unary,
        { sleepFn, baseInterval: TimeSpan.milliseconds(10), scale: 2, maxRetries: 3 },
        vi.fn(),
        replayOnly("check"),
      );
      await expect(send(client)).rejects.toThrow(UNREACHABLE_MESSAGE);
      expect(sleepFn.mock.calls.map(([d]) => new TimeSpan(d).milliseconds)).toEqual([
        10, 20, 40,
      ]);
    });
  });

  it("should warn on the console about a retry by default", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    try {
      const unary = failingUnary(
        new Unreachable({ message: UNREACHABLE_MESSAGE, delivered: false }),
      );
      const client = unaryWithBreaker(unary, { ...NO_SLEEP, maxRetries: 1 });
      await expect(send(client)).rejects.toThrow(UNREACHABLE_MESSAGE);
      expect(warn).toHaveBeenCalledTimes(1);
    } finally {
      warn.mockRestore();
    }
  });
});
