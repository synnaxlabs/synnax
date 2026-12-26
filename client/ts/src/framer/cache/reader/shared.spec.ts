// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler, Series, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import { framer } from "@/framer";
import { reader } from "@/framer/cache/reader";
import {
  AccessDeniedError,
  NotFoundError,
  UnexpectedError,
  Unreachable,
} from "@/index";

interface Request {
  keys: channel.Key[];
  id?: string;
}

const frameOf = (keys: channel.Key[]): framer.Frame =>
  new framer.Frame(
    keys,
    keys.map((key) => new Series(new Float64Array([key]))),
  );

// Returns a reader that records the channels of each read of the Core, which answer
// takes or refuses.
const createShared = (
  answer: (keys: channel.Key[]) => framer.Frame | Promise<framer.Frame> = frameOf,
  paired = false,
) => {
  const calls: channel.Key[][] = [];
  const shared = new reader.Shared<Request>({
    batchDebounce: TimeSpan.milliseconds(5),
    paired,
    id: ({ id = "" }) => id,
    read: async (_, keys) => {
      calls.push([...keys].sort());
      return await answer(keys);
    },
  });
  const readAll = async (...requests: channel.Key[][]) =>
    await Promise.allSettled(requests.map(async (keys) => await shared.read({ keys })));
  return { shared, calls, readAll };
};

const refusing =
  (...refused: channel.Key[]) =>
  (keys: channel.Key[]): framer.Frame => {
    const denied = keys.find((key) => refused.includes(key));
    if (denied != null) throw new AccessDeniedError(`no access to ${denied}`);
    return frameOf(keys);
  };

const rejectedWith = (message: string) => ({
  status: "rejected",
  reason: { message: expect.stringContaining(message) },
});

const refusedFor = (key: channel.Key) => rejectedWith(`no access to ${key}`);

const FULFILLED = { status: "fulfilled" };

const hang = async (): Promise<framer.Frame> => await new Promise(() => {});

describe("Shared", () => {
  it("should read each channel of the requests with one id once", async () => {
    const { calls, readAll } = createShared();
    const results = await readAll([1, 2], [2, 3], [1, 2]);
    expect(results).toMatchObject([FULFILLED, FULFILLED, FULFILLED]);
    expect(calls).toEqual([[1, 2, 3]]);
  });

  it("should read requests with other ids apart", async () => {
    const { shared, calls } = createShared();
    await Promise.all([
      shared.read({ keys: [1], id: "a" }),
      shared.read({ keys: [2], id: "b" }),
    ]);
    expect(calls).toEqual([[1], [2]]);
  });

  describe("a read that the Core refuses", () => {
    it("should give each request its own result", async () => {
      const { calls, readAll } = createShared(refusing(2));
      const results = await readAll([1], [2], [3]);
      expect(results).toMatchObject([FULFILLED, refusedFor(2), FULFILLED]);
      expect(calls).toEqual([[1, 2, 3], [1], [2], [3]]);
    });

    it("should settle a request while another one still reads alone", async () => {
      const { shared } = createShared(async (keys) => {
        if (keys.length > 1) throw new NotFoundError("channel not found");
        return keys.includes(2) ? await hang() : frameOf(keys);
      });
      const hung = expect(shared.read({ keys: [2] })).rejects.toThrow("closed");
      await expect(shared.read({ keys: [1] })).resolves.toBeDefined();
      shared.close();
      await hung;
    });

    it("should not read again when the Core cannot be reached", async () => {
      const { calls, readAll } = createShared(() => {
        throw new Unreachable({ message: "the Core is down" });
      });
      const rejected = rejectedWith("the Core is down");
      expect(await readAll([1], [2])).toMatchObject([rejected, rejected]);
      expect(calls).toHaveLength(1);
    });
  });

  describe("a paired read that the Core refuses", () => {
    it("should read the requests that pass alone together again", async () => {
      const { calls, readAll } = createShared(refusing(2), true);
      const results = await readAll([1], [2], [3]);
      expect(results).toMatchObject([FULFILLED, refusedFor(2), FULFILLED]);
      expect(calls).toEqual([[1, 2, 3], [1], [2], [3], [1, 3]]);
    });

    it("should not read the one request that passes alone again", async () => {
      const { calls, readAll } = createShared(refusing(2), true);
      const results = await readAll([1], [2], [1]);
      expect(results).toMatchObject([FULFILLED, refusedFor(2), FULFILLED]);
      expect(calls).toEqual([[1, 2], [1], [2]]);
    });

    it("should refuse a request for the channels it asked for together", async () => {
      const { calls, readAll } = createShared(refusing(2), true);
      const results = await readAll([1, 2], [3]);
      expect(results).toMatchObject([refusedFor(2), FULFILLED]);
      expect(calls).toEqual([[1, 2, 3], [1, 2], [3]]);
    });

    it("should give each request that fails alone its own error", async () => {
      const { calls, readAll } = createShared(refusing(1, 2), true);
      expect(await readAll([1], [2])).toMatchObject([refusedFor(1), refusedFor(2)]);
      expect(calls).toHaveLength(3);
    });

    it("should reject every request when only their read together fails", async () => {
      const { calls, readAll } = createShared((keys) => {
        if (keys.length > 1) throw new UnexpectedError("too many channels");
        return frameOf(keys);
      }, true);
      const rejected = rejectedWith("too many channels");
      expect(await readAll([1], [2])).toMatchObject([rejected, rejected]);
      expect(calls).toEqual([[1, 2], [1], [2]]);
    });

    it("should not read again when the Core cannot be reached", async () => {
      const { calls, readAll } = createShared(() => {
        throw new Unreachable({ message: "the Core is down" });
      }, true);
      const rejected = rejectedWith("the Core is down");
      expect(await readAll([1], [2])).toMatchObject([rejected, rejected]);
      expect(calls).toHaveLength(1);
    });
  });

  describe("close", () => {
    const CLOSED = "telemetry reader is closed";

    it("should reject the reads that wait and the reads in flight", async () => {
      const { shared, calls } = createShared(hang);
      const inFlight = expect(shared.read({ keys: [1] })).rejects.toThrow(CLOSED);
      await expect.poll(() => calls).toHaveLength(1);
      const waiting = expect(shared.read({ keys: [2] })).rejects.toThrow(CLOSED);
      shared.close();
      await Promise.all([inFlight, waiting]);
      expect(calls).toEqual([[1]]);
    });

    it("should reject a read after it", async () => {
      const { shared } = createShared();
      shared.close();
      await expect(shared.read({ keys: [1] })).rejects.toThrow(CLOSED);
    });

    it("should not read the requests that passed again", async () => {
      const { shared, calls, readAll } = createShared((keys) => {
        const frame = refusing(2)(keys);
        if (keys.includes(3)) shared.close();
        return frame;
      }, true);
      await readAll([1], [2], [3]);
      await scheduler.nextTask();
      expect(calls).toEqual([[1, 2, 3], [1], [2], [3]]);
    });
  });
});
