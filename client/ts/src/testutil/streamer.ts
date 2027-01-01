// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF } from "@synnaxlabs/freighter";
import { DataType, disposable, errors } from "@synnaxlabs/x";

import type { channel } from "@/channel";
import type { framer } from "@/framer";

/** A change stream that delivers the frames a spec pushes, in push order. */
export class PushStreamer implements framer.Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  keys: channel.Key[] = [];
  private readonly frames: framer.Frame[] = [];
  private done = false;
  private dropped = false;
  // A read waits for a push, drop, or close and sets no timer, so a spec on fake timers
  // advances them with no reads in between.
  private wakers: Array<() => void> = [];

  private wake(): void {
    const wakers = this.wakers;
    this.wakers = [];
    for (const wake of wakers) wake();
  }

  push(frame: framer.Frame): void {
    this.frames.push(frame);
    this.wake();
  }

  /** Fails the read after the pushed frames, so the cache opens a new stream. */
  drop(): void {
    this.dropped = true;
    this.wake();
  }

  async update(): Promise<void> {}

  close(): void {
    this.done = true;
    this.wake();
  }

  async next(): Promise<IteratorResult<framer.Frame>> {
    while (!this.done) {
      const frame = this.frames.shift();
      if (frame != null) return { done: false, value: frame };
      if (this.dropped) throw new Error("stream dropped");
      await new Promise<void>((resolve) => this.wakers.push(resolve));
    }
    return { done: true, value: undefined };
  }

  async read(): Promise<framer.Frame> {
    const res = await this.next();
    if (res.done) throw new EOF();
    return res.value;
  }

  [Symbol.asyncIterator](): AsyncIterator<framer.Frame> {
    return this;
  }
}

/** Returns whether a JSON series of frame holds marker. */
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
export class FrameHold {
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
    for (const frame of this.held.splice(0, i + 1)) this.deliver(frame);
    return true;
  }

  releaseAll(): void {
    this.holding = false;
    for (const frame of this.held.splice(0)) this.deliver(frame);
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
      for (const { reject } of this.readers.splice(0)) reject(error);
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
