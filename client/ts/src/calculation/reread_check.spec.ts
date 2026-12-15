// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Middleware } from "@synnaxlabs/freighter";
import { DataType, errors, id } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import type { channel } from "@/channel";
import type { framer } from "@/framer";
import { ValidationError } from "@/index";
import {
  countRequests,
  createTestClient,
  RECONCILE_RETRY,
  retrievesOf,
  waitForCacheCurrent,
} from "@/testutil";

const REFUSED = "the check refused the read";

/** Reports whether the error, or any error in its cause chain, is a refused read. */
const isRefusal = (err: unknown): boolean =>
  err instanceof Error && (err.message === REFUSED || isRefusal(err.cause));

/**
 * Holds each response of a target whose request went out after hold(), until release().
 * The re-read is the first such request after a response of the trigger. Between
 * refuse() and allow(), each request of the target fails before it goes out.
 */
class ResponseHold {
  readonly middleware: Middleware;
  rereadHeld = false;
  private refused = false;
  private triggered = false;
  private rereadSent = false;
  private gate: Promise<void> | null = null;
  private open: () => void = () => {};

  constructor(target: RegExp, trigger: RegExp) {
    this.middleware = async (ctx, next) => {
      // A background read, such as a reconcile after a missed marker, can go out
      // before hold() and answer after it.
      const { gate } = this;
      const held = gate != null && target.test(ctx.target);
      if (this.refused && target.test(ctx.target)) throw new Error(REFUSED);
      const reread = held && this.triggered && !this.rereadSent;
      if (reread) this.rereadSent = true;
      const out = await next(ctx);
      if (gate != null && trigger.test(ctx.target)) this.triggered = true;
      if (held) {
        if (reread) this.rereadHeld = true;
        await gate;
      }
      return out;
    };
  }

  refuse(): void {
    this.refused = true;
  }

  allow(): void {
    this.refused = false;
  }

  hold(): void {
    this.gate = new Promise((resolve) => {
      this.open = resolve;
    });
  }

  release(): void {
    this.gate = null;
    this.open();
  }
}

interface Reader {
  resolve: (frame: framer.Frame) => void;
  reject: (error: Error) => void;
}

/** Wraps the streamers of a client, and holds their frames from hold() on. */
class FrameHold {
  opened = false;
  private holding = false;
  private error: Error | null = null;
  private readonly held: framer.Frame[] = [];
  private readonly ready: framer.Frame[] = [];
  private readonly readers: Reader[] = [];

  wrap(inner: framer.Streamer): framer.Streamer {
    this.opened = true;
    void this.pump(inner);
    return new Proxy(inner, {
      get: (target, prop) => {
        if (prop === "read") return async () => await this.next();
        const value: unknown = Reflect.get(target, prop, target);
        return typeof value === "function" ? value.bind(target) : value;
      },
    });
  }

  hold(): void {
    this.holding = true;
  }

  releaseAll(): void {
    this.holding = false;
    this.held.splice(0).forEach((frame) => this.deliver(frame));
  }

  private async pump(inner: framer.Streamer): Promise<void> {
    try {
      for (;;) {
        const frame = await inner.read();
        if (this.holding) this.held.push(frame);
        else this.deliver(frame);
      }
    } catch (exc) {
      const error = errors.fromUnknown(exc);
      this.error = error;
      this.readers.splice(0).forEach(({ reject }) => reject(error));
    }
  }

  private deliver(frame: framer.Frame): void {
    const reader = this.readers.shift();
    if (reader != null) reader.resolve(frame);
    else this.ready.push(frame);
  }

  private async next(): Promise<framer.Frame> {
    const frame = this.ready.shift();
    if (frame != null) return frame;
    if (this.error != null) throw this.error;
    return await new Promise((resolve, reject) =>
      this.readers.push({ resolve, reject }),
    );
  }
}

const INITIAL = "return i32(1)";
const NEXT = "return f64(1)";

/** Counts the writes to the key, echoes that leave its record as it was included. */
const countWrites = (
  store: channel.Client["store"],
  key: channel.Key,
): { count: () => number; release: () => void } => {
  let count = 0;
  const release = store.hold({
    held: () => [key],
    written: (keys) => {
      if (keys.includes(key)) count++;
    },
  });
  return { count: () => count, release };
};

interface HeldClient {
  client: ReturnType<typeof createTestClient>;
  frames: FrameHold;
  retrieves: ResponseHold;
}

/** Opens a client whose channel reads and change stream the spec can hold. */
const openHeldClient = (): HeldClient => {
  const retrieves = new ResponseHold(
    /\/channel\/retrieve(\?|$)/,
    /\/calculation\/(create|dispatch|delete)(\?|$)/,
  );
  const frames = new FrameHold();
  const client = createTestClient({
    middleware: [retrieves.middleware],
    // A refused read that the client makes on its own, such as a fetch of a channel
    // that another spec file changes or a reconcile, reports an internal error. Every
    // other one still reaches the console.
    onInternalError: (error) => {
      if (!isRefusal(error)) console.error(error);
    },
  });
  const open = client.openStreamer.bind(client);
  client.openStreamer = async (config) => frames.wrap(await open(config));
  return { client, frames, retrieves };
};

describe("Check: the re-read of a calculation dispatch", () => {
  let client: ReturnType<typeof createTestClient>;
  let frames: FrameHold;
  let retrieves: ResponseHold;
  let output: channel.Channel;
  let calculation: string;

  beforeEach(async () => {
    ({ client, frames, retrieves } = openHeldClient());
    const created = await client.calculations.create({
      name: id.create(),
      expression: INITIAL,
    });
    calculation = created.key;
    output = await client.channels.retrieve(created.output);
    expect(output.dataType).toEqual(DataType.INT32);
    // The dispatch re-reads only the cached outputs that name their calculation.
    expect(output.payload.calculation).toEqual(calculation);
    // The read of the output is a cache miss. Wait out the refetch that a miss can
    // start, or a case can hold that refetch in place of the re-read.
    await countRequests(client);
    expect(frames.opened).toBe(true);
  });

  afterEach(async () => {
    frames.releaseAll();
    retrieves.release();
    await client.close();
  });

  it("Should cache the new data type from the re-read alone", async () => {
    frames.hold();
    await client.calculations.setExpression(calculation, NEXT);
    expect(client.channels.store.get(output.key)?.dataType).toEqual(DataType.FLOAT64);
  });

  it("Should cache the new data type when its own echo comes mid-read", async () => {
    const { store } = client.channels;
    frames.hold();
    retrieves.hold();
    const set = client.calculations.setExpression(calculation, NEXT);
    try {
      await expect.poll(() => retrieves.rereadHeld).toBe(true);
      const writes = countWrites(store, output.key);
      frames.releaseAll();
      // The echo drops the re-read, so only the echo can bring the new data type.
      await expect.poll(() => writes.count()).toBeGreaterThan(0);
      writes.release();
      await expect
        .poll(() => store.get(output.key)?.dataType)
        .toEqual(DataType.FLOAT64);
    } finally {
      retrieves.release();
      await set;
    }
    expect(store.get(output.key)?.dataType).toEqual(DataType.FLOAT64);
  });
});

describe("Check: the re-read of a calculation create and delete", () => {
  const root = createTestClient();
  let client: ReturnType<typeof createTestClient>;
  let frames: FrameHold;
  let retrieves: ResponseHold;

  beforeEach(() => {
    ({ client, frames, retrieves } = openHeldClient());
  });

  afterEach(async () => {
    frames.releaseAll();
    retrieves.release();
    await client.close();
  });

  /** Creates virtual channels that the client caches and no calculation writes. */
  const cacheOutputs = async (count: number): Promise<channel.Key[]> => {
    const created = await root.channels.create(
      Array.from({ length: count }, () => ({
        name: id.create(),
        dataType: DataType.FLOAT64,
        virtual: true,
      })),
    );
    const keys = created.map(({ key }) => key);
    await client.connect();
    await waitForCacheCurrent(client);
    await client.channels.retrieve(keys);
    expect(frames.opened).toBe(true);
    return keys;
  };

  /** The fields of a cached channel that its calculation sets. */
  const cached = (key: channel.Key) => {
    const ch = client.channels.store.get(key);
    if (ch == null) throw new Error("the client does not cache the channel");
    const { calculated, dataType, payload } = ch;
    return {
      calculated,
      dataType: dataType.toString(),
      calculation: payload.calculation,
    };
  };

  const NONE = { calculated: false, calculation: undefined };

  it(
    "Should cache every created calculation from the re-read alone",
    { retry: RECONCILE_RETRY },
    async () => {
      const [a, b, other] = await cacheOutputs(3);
      const count = await countRequests(client);
      frames.hold();
      const [first, second] = await client.calculations.create([
        { output: a, expression: INITIAL },
        { output: b, expression: "return i64(2)" },
      ]);
      expect(cached(a)).toEqual({
        calculated: true,
        dataType: "int32",
        calculation: first.key,
      });
      expect(cached(b)).toEqual({
        calculated: true,
        dataType: "int64",
        calculation: second.key,
      });
      expect(cached(other)).toMatchObject(NONE);
      expect(retrievesOf(count, [a, b, other])).toHaveLength(1);
    },
  );

  it(
    "Should read no output that the client does not cache",
    { retry: RECONCILE_RETRY },
    async () => {
      const [uncached] = (
        await root.channels.create([
          { name: id.create(), dataType: DataType.FLOAT64, virtual: true },
        ])
      ).map(({ key }) => key);
      const [other] = await cacheOutputs(1);
      const count = await countRequests(client);
      frames.hold();
      const made = await client.calculations.create([
        { output: uncached, expression: INITIAL },
        { name: id.create(), expression: INITIAL },
      ]);
      await client.calculations.delete(made.map(({ key }) => key));
      expect(retrievesOf(count, [uncached, other, made[1].output])).toEqual([]);
      expect(client.channels.store.has(uncached)).toBe(false);
      expect(client.channels.store.has(made[1].output)).toBe(false);
    },
  );

  it("Should cache the calculation when its echo comes mid-read", async () => {
    const { store } = client.channels;
    const [output] = await cacheOutputs(1);
    frames.hold();
    retrieves.hold();
    const create = client.calculations.create({ output, expression: INITIAL });
    try {
      await expect.poll(() => retrieves.rereadHeld).toBe(true);
      const writes = countWrites(store, output);
      frames.releaseAll();
      await expect.poll(() => writes.count()).toBeGreaterThan(0);
      writes.release();
    } finally {
      retrieves.release();
    }
    const { key } = await create;
    const want = {
      calculated: true,
      dataType: "int32",
      calculation: key,
    };
    expect(cached(output)).toEqual(want);
  });

  it("Should cache no calculation after a delete, from the re-read alone", async () => {
    const [a, b] = await cacheOutputs(2);
    const made = await client.calculations.create([
      { output: a, expression: INITIAL },
      { output: b, expression: INITIAL },
    ]);
    expect(cached(a).calculation).toEqual(made[0].key);
    frames.hold();
    await client.calculations.delete(made.map(({ key }) => key));
    expect(cached(a)).toEqual({ ...NONE, dataType: "int32" });
    expect(cached(b)).toEqual({ ...NONE, dataType: "int32" });
  });

  it("Should cache no calculation when the echo comes mid-read", async () => {
    const { store } = client.channels;
    const [output] = await cacheOutputs(1);
    const { key } = await client.calculations.create({ output, expression: INITIAL });
    await expect.poll(() => cached(output).calculation).toEqual(key);
    frames.hold();
    retrieves.hold();
    const remove = client.calculations.delete(key);
    try {
      await expect.poll(() => retrieves.rereadHeld).toBe(true);
      const writes = countWrites(store, output);
      frames.releaseAll();
      await expect.poll(() => writes.count()).toBeGreaterThan(0);
      writes.release();
    } finally {
      retrieves.release();
    }
    await remove;
    expect(cached(output)).toMatchObject(NONE);
  });

  it("Should cache the calculation that replaced the deleted one", async () => {
    const [output] = await cacheOutputs(1);
    const { key } = await client.calculations.create({ output, expression: INITIAL });
    frames.hold();
    await root.calculations.delete(key);
    const next = await root.calculations.create({ output, expression: NEXT });
    expect(cached(output).calculation).toEqual(key);
    await client.calculations.delete(key);
    expect(cached(output)).toEqual({
      calculated: true,
      dataType: "float64",
      calculation: next.key,
    });
  });

  it("Should drop an output that went before its calculation", async () => {
    const [output, kept] = await cacheOutputs(2);
    const made = await client.calculations.create([
      { output, expression: INITIAL },
      { output: kept, expression: INITIAL },
    ]);
    frames.hold();
    await root.channels.delete(output);
    expect(client.channels.store.has(output)).toBe(true);
    await client.calculations.delete(made.map(({ key }) => key));
    expect(client.channels.store.has(output)).toBe(false);
    expect(cached(kept)).toMatchObject(NONE);
  });

  it("Should fail a create whose read fails, and keep the calculation", async () => {
    const [output] = await cacheOutputs(1);
    frames.hold();
    retrieves.refuse();
    const input = { output, expression: INITIAL };
    await expect(client.calculations.create(input)).rejects.toThrow(REFUSED);
    retrieves.allow();
    const [calc] = await client.calculations.retrieve({
      where: { output: { eq: output } },
    });
    expect(calc).toMatchObject(input);
    await expect(client.calculations.create(input)).rejects.toSatisfy(
      ValidationError.matches,
    );
  });

  it("Should bring the output up to date at a second delete", async () => {
    const [output] = await cacheOutputs(1);
    const { key } = await client.calculations.create({ output, expression: INITIAL });
    frames.hold();
    retrieves.refuse();
    await expect(client.calculations.delete(key)).rejects.toThrow(REFUSED);
    retrieves.allow();
    expect(cached(output).calculation).toEqual(key);
    await client.calculations.delete(key);
    expect(cached(output)).toMatchObject(NONE);
  });
});
