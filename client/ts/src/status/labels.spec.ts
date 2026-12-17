// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { EOF } from "@synnaxlabs/freighter";
import { disposable, TimeSpan, uuid } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import type { channel } from "@/channel";
import type { framer } from "@/framer";
import { query } from "@/query";
import { type LabelEdit, LabelEdits } from "@/status/labels";
import { create } from "@/status/status";
import type { Key, Status } from "@/status/types.gen";

/** A change stream that delivers nothing until it drops. */
class DroppingStreamer implements framer.Streamer {
  declare [Symbol.dispose]: () => void;
  declare [Symbol.asyncDispose]: () => Promise<void>;
  static {
    disposable.implement(this);
  }

  keys: channel.Key[] = [];
  private readonly ended = Promise.withResolvers<IteratorResult<framer.Frame>>();

  async update(): Promise<void> {}

  close(): void {
    this.ended.resolve({ done: true, value: undefined });
  }

  drop(): void {
    this.ended.reject(new Error("the stream dropped"));
  }

  async next(): Promise<IteratorResult<framer.Frame>> {
    return await this.ended.promise;
  }

  async read(): Promise<framer.Frame> {
    const res = await this.next();
    if (res.done === true) throw new EOF();
    return res.value;
  }

  [Symbol.asyncIterator](): AsyncIterator<framer.Frame> {
    return this;
  }
}

interface Sent {
  edit: LabelEdit;
  done: PromiseWithResolvers<void>;
}

const createEdits = (openStreamer: framer.StreamOpener | null = null) => {
  const cache = new query.Cache({
    openStreamer,
    breaker: { baseInterval: TimeSpan.milliseconds(1) },
    onError: vi.fn(),
  });
  onTestFinished(async () => await cache.close());
  const store = cache.createTable<Key, Status>({ name: "statuses" });
  const sent: Sent[] = [];
  const edits = new LabelEdits({
    store,
    cache,
    send: async (_, edit) => {
      const done = Promise.withResolvers<void>();
      sent.push({ edit, done });
      await done.promise;
    },
  });
  const status = create({ variant: "info", message: "started" }) as Status;
  store.set(status.key, status);
  const labelsOf = (): string[] | undefined => store.get(status.key)?.labels;
  return { cache, store, sent, edits, status, labelsOf };
};

describe("LabelEdits", () => {
  it("should drop only a rejected edit and still send the edits after it", async () => {
    const { sent, edits, status, labelsOf } = createEdits();
    const [l1, l2] = [uuid.create(), uuid.create()];
    const first = edits.edit(status.key, { added: [l1], removed: [] });
    const second = edits.edit(status.key, { added: [l2], removed: [] });
    expect(labelsOf()).toEqual([l1, l2]);
    await expect.poll(() => sent.length).toBe(1);
    sent[0].done.reject(new Error("access denied"));
    await expect(first).rejects.toThrow("access denied");
    expect(labelsOf()).toEqual([l2]);
    await expect.poll(() => sent.length).toBe(2);
    expect(sent[1].edit.added).toEqual([l2]);
    sent[1].done.resolve();
    await second;
    expect(labelsOf()).toEqual([l2]);
  });

  it("should release a status when the stream is down as its edit returns", async () => {
    const { store, sent, edits, status, labelsOf } = createEdits();
    const label = uuid.create();
    const editing = edits.edit(status.key, { added: [label], removed: [] });
    await expect.poll(() => sent.length).toBe(1);
    sent[0].done.resolve();
    await editing;
    expect(labelsOf()).toEqual([label]);
    store.set(status.key, status);
    expect(labelsOf()).toEqual([]);
  });

  it("should release a held status when the stream drops", async () => {
    const streamers: DroppingStreamer[] = [];
    const { cache, store, sent, edits, status, labelsOf } = createEdits(async () => {
      const s = new DroppingStreamer();
      streamers.push(s);
      return s;
    });
    await cache.ensureStreaming();
    expect(cache.live).toBe(true);
    const label = uuid.create();
    const editing = edits.edit(status.key, { added: [label], removed: [] });
    await expect.poll(() => sent.length).toBe(1);
    sent[0].done.resolve();
    await editing;
    // The stream is live, so the status shows the edit until an echo holds it.
    store.set(status.key, status);
    expect(labelsOf()).toEqual([label]);
    const down = Promise.withResolvers<void>();
    cache.onStreamDown(() => down.resolve());
    streamers[0].drop();
    await down.promise;
    expect(labelsOf()).toEqual([label]);
    store.set(status.key, status);
    expect(labelsOf()).toEqual([]);
  });

  it("should keep a status deleted while its edit is in flight", async () => {
    const { store, sent, edits, status, labelsOf } = createEdits();
    const editing = edits.edit(status.key, { added: [uuid.create()], removed: [] });
    await expect.poll(() => sent.length).toBe(1);
    store.delete(status.key);
    sent[0].done.resolve();
    await editing;
    expect(labelsOf()).toBeUndefined();
  });
});
