// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type record, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { query } from "@/query";
import { space } from "@/query/space";

interface Rec extends record.Keyed<string> {
  key: string;
  value: number;
}
type SearchQ = { searchTerm: string };

const rec = (key: string, value: number): Rec => ({ key, value });
const q: SearchQ = { searchTerm: "x" };

const newSpace = (
  fetch: (query: SearchQ) => Promise<string[]>,
  hooks: space.Hooks = {},
) => {
  const table = new query.Table<string, Rec>({ name: "documents", onError: () => {} });
  table.set([rec("a", 1), rec("b", 2), rec("c", 3)]);
  const answers = new space.Space<SearchQ, Rec[], string, Rec>(
    {
      name: "things",
      table,
      fetch,
      compose: (records) => records,
      serverFields: ["searchTerm"],
    },
    { teardownGrace: TimeSpan.seconds(5), onError: () => {}, ...hooks },
  );
  return { table, answers };
};

const useFakeTimers = (): void => {
  vi.useFakeTimers();
  onTestFinished(() => {
    vi.useRealTimers();
  });
};

const debounce = space.DEFAULT_DEBOUNCE.milliseconds;

describe("Check: one refetch in flight per server-computed answer", () => {
  it("should fetch nothing after a close during a refetch that a change raced", async () => {
    const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
    const { table, answers } = newSpace(fetch);
    answers.onChange(q, vi.fn());
    await answers.retrieve(q);
    useFakeTimers();
    const held = Promise.withResolvers<string[]>();
    fetch.mockImplementationOnce(async () => await held.promise);
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(2);
    table.set("z", rec("z", 10));
    answers.close();
    held.resolve(["b"]);
    await vi.advanceTimersByTimeAsync(0);
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(10 * debounce);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("should fetch nothing after a close during a refetch", async () => {
    const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
    const { table, answers } = newSpace(fetch);
    answers.onChange(q, vi.fn());
    await answers.retrieve(q);
    useFakeTimers();
    const held = Promise.withResolvers<string[]>();
    fetch.mockImplementationOnce(async () => await held.promise);
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(2);
    answers.close();
    held.resolve(["b"]);
    await vi.advanceTimersByTimeAsync(0);
    expect(vi.getTimerCount()).toBe(0);
    await vi.advanceTimersByTimeAsync(10 * debounce);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("should refetch a change after a reset while the replaced refetch is in flight", async () => {
    const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
    const { table, answers } = newSpace(fetch);
    answers.onChange(q, vi.fn());
    await answers.retrieve(q);
    useFakeTimers();
    const held = Promise.withResolvers<string[]>();
    fetch.mockImplementationOnce(async () => await held.promise);
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(2);
    answers.reset();
    fetch.mockImplementationOnce(async () => ["c"]);
    table.set("z", rec("z", 10));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(answers.getCached(q)).toEqual([rec("c", 3)]);
    held.resolve(["b"]);
    await vi.advanceTimersByTimeAsync(0);
    expect(answers.getCached(q)).toEqual([rec("c", 3)]);
  });

  it("should refetch once more after a failed refetch of a ready answer that a change raced", async () => {
    const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
    const { table, answers } = newSpace(fetch);
    answers.onChange(q, vi.fn());
    await answers.retrieve(q);
    useFakeTimers();
    const failed = Promise.withResolvers<string[]>();
    fetch
      .mockImplementationOnce(async () => await failed.promise)
      .mockImplementationOnce(async () => ["b"]);
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(2);
    table.set("z", rec("z", 10));
    failed.reject(new Error("unavailable"));
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(3);
    expect(answers.getCached(q)).toEqual([rec("b", 2)]);
  });

  it("should publish the newest answer when an epoch bump replaces a refetch that a change raced", async () => {
    let bump!: (epoch: number) => void;
    const fetch = vi.fn(async (_: SearchQ): Promise<string[]> => ["a"]);
    const { table, answers } = newSpace(fetch, {
      onEpoch: (callback) => ((bump = callback), () => {}),
    });
    answers.onChange(q, vi.fn());
    await answers.retrieve(q);
    useFakeTimers();
    const older = Promise.withResolvers<string[]>();
    const epoch = Promise.withResolvers<string[]>();
    fetch
      .mockImplementationOnce(async () => await older.promise)
      .mockImplementationOnce(async () => await epoch.promise)
      .mockImplementationOnce(async () => ["c"]);
    table.set("z", rec("z", 9));
    await vi.advanceTimersByTimeAsync(debounce);
    table.set("z", rec("z", 10));
    bump(2);
    expect(fetch).toHaveBeenCalledTimes(3);
    epoch.resolve(["b"]);
    await vi.advanceTimersByTimeAsync(0);
    expect(answers.getCached(q)).toEqual([rec("b", 2)]);
    older.resolve(["a"]);
    await vi.advanceTimersByTimeAsync(debounce);
    expect(fetch).toHaveBeenCalledTimes(4);
    expect(answers.getCached(q)).toEqual([rec("c", 3)]);
  });
});
