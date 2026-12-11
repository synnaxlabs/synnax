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

import { channel } from "@/channel";
import type { framer } from "@/framer";
import { createTestClient, waitForCacheCurrent } from "@/testutil";

/** Holds each response of a target from hold() until release(). */
class ResponseHold {
  readonly middleware: Middleware;
  held = 0;
  private gate: Promise<void> | null = null;
  private open: () => void = () => {};

  constructor(target: RegExp) {
    this.middleware = async (ctx, next) => {
      const out = await next(ctx);
      const { gate } = this;
      if (gate != null && target.test(ctx.target)) {
        this.held++;
        await gate;
      }
      return out;
    };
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

const holds = (frame: framer.Frame, marker: string): boolean =>
  frame.uniqueNames.some((name) => {
    const series = frame.get(name);
    return (
      series.dataType?.equals(DataType.JSON) === true &&
      series.toStrings().some((sample) => sample.includes(marker))
    );
  });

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

  /** Releases the held frames up to the first that holds the marker, if one does. */
  releaseThrough(marker: string): boolean {
    const i = this.held.findIndex((frame) => holds(frame, marker));
    if (i === -1) return false;
    this.held.splice(0, i + 1).forEach((frame) => this.deliver(frame));
    return true;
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

describe("Check: the re-read of a calculation dispatch", () => {
  let client: ReturnType<typeof createTestClient>;
  let frames: FrameHold;
  let retrieves: ResponseHold;
  let output: channel.Channel;
  let calculation: string;

  beforeEach(async () => {
    retrieves = new ResponseHold(/\/channel\/retrieve(\?|$)/);
    frames = new FrameHold();
    client = createTestClient({ middleware: [retrieves.middleware] });
    const open = client.openStreamer.bind(client);
    client.openStreamer = async (config) => frames.wrap(await open(config));
    output = await client.channels.create({
      name: id.create(),
      dataType: DataType.INT32,
      expression: INITIAL,
    });
    expect(output.dataType).toEqual(DataType.INT32);
    const key = output.payload.calculation;
    if (key == null) throw new Error("the output names no calculation");
    calculation = key;
    await client.channels.retrieve(output.key);
    await waitForCacheCurrent(client);
    expect(frames.opened).toBe(true);
  });

  afterEach(async () => {
    frames.releaseAll();
    retrieves.release();
    await client.close();
  });

  it("Should cache the new data type when a rename echo comes mid-read", async () => {
    const { store } = client.channels;
    // The order of the Console form: the rename, then the calculation.
    const name = id.create();
    frames.hold();
    await client.channels.dispatch(output.key, channel.rename({ name }));
    retrieves.hold();
    const set = client.calculations.setExpression(calculation, NEXT);
    try {
      await expect.poll(() => retrieves.held).toBe(1);
      const writes = countWrites(store, output.key);
      await expect.poll(() => frames.releaseThrough(name)).toBe(true);
      await expect.poll(() => writes.count()).toBeGreaterThan(0);
      writes.release();
      // The frame of the calculation, which holds the new data type, is still held.
      expect(store.get(output.key)?.dataType).toEqual(DataType.INT32);
    } finally {
      retrieves.release();
      await set;
    }
    const cached = store.get(output.key)?.dataType;
    const other = createTestClient();
    try {
      const stored = await other.channels.retrieve(output.key);
      expect(stored.dataType).toEqual(DataType.FLOAT64);
    } finally {
      await other.close();
    }
    expect(cached).toEqual(DataType.FLOAT64);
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
      await expect.poll(() => retrieves.held).toBe(1);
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
