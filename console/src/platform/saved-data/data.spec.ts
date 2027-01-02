// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { SavedData } from "@/platform/saved-data";

describe("compareSizes", () => {
  it("should put the largest first", () => {
    expect([1_000, 3_000_000, 20].sort(SavedData.compareSizes)).toEqual([
      3_000_000, 1_000, 20,
    ]);
  });

  it("should keep the order of sizes that read the same", () => {
    const sizes = [20_100_001, 20_100_002, 20_100_000];
    expect(new Set(sizes.map(SavedData.nameSize)).size).toBe(1);
    expect(sizes.toSorted(SavedData.compareSizes)).toEqual(sizes);
  });
});

describe("useLoaded", () => {
  const REFRESH = TimeSpan.milliseconds(5);

  it("should load again after each answer when it refreshes", async () => {
    let count = 0;
    const load = async () => await Promise.resolve(++count);
    const { result } = renderHook(() =>
      SavedData.useLoaded("a", load, { refresh: REFRESH }),
    );
    await waitFor(() => expect(result.current.value).toBeGreaterThan(3));
    expect(result.current.current).toBe(true);
  });

  it("should wait as long as the time of the last load asks for", async () => {
    let count = 0;
    const load = async () => await Promise.resolve(++count);
    const pause = vi.fn<SavedData.Pause>(() => REFRESH);
    const { result } = renderHook(() =>
      SavedData.useLoaded("a", load, { refresh: pause }),
    );
    await waitFor(() => expect(result.current.value).toBeGreaterThan(2));
    expect(pause.mock.calls[0][0]).toBeInstanceOf(TimeSpan);
  });

  it("should load an old answer again at once when the refresh comes back", async () => {
    const load = vi.fn(async () => await Promise.resolve(1));
    const { result, rerender } = renderHook(
      ({ refresh }: { refresh?: TimeSpan }) =>
        SavedData.useLoaded("a", load, { refresh }),
      { initialProps: {} },
    );
    await waitFor(() => expect(result.current.value).toBe(1));
    const now = performance.now.bind(performance);
    const later = TimeSpan.minutes(2).milliseconds;
    const spy = vi.spyOn(performance, "now").mockImplementation(() => now() + later);
    onTestFinished(() => spy.mockRestore());
    rerender({ refresh: TimeSpan.minutes(1) });
    await waitFor(() => expect(load).toHaveBeenCalledTimes(2));
  });

  it("should load once per key when it does not refresh", async () => {
    const load = vi.fn(async () => await Promise.resolve(1));
    const { result, rerender } = renderHook(
      ({ key }) => SavedData.useLoaded(key, load),
      { initialProps: { key: "a" } },
    );
    await waitFor(() => expect(result.current.value).toBe(1));
    rerender({ key: "b" });
    await waitFor(() => expect(load).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(result.current.current).toBe(true));
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("should keep the answer current while a new version loads", async () => {
    let count = 0;
    const load = async () => await Promise.resolve(++count);
    const seen: boolean[] = [];
    const { result, rerender } = renderHook(
      ({ version }) => {
        const loaded = SavedData.useLoaded("a", load, { version });
        seen.push(loaded.current);
        return loaded;
      },
      { initialProps: { version: "1" } },
    );
    await waitFor(() => expect(result.current.value).toBe(1));
    rerender({ version: "2" });
    await waitFor(() => expect(result.current.value).toBe(2));
    expect(seen.slice(seen.indexOf(true))).not.toContain(false);
  });

  it("should keep only the last answer when the load for another key fails", async () => {
    const load = vi.fn(async () => await Promise.resolve(1));
    const { result, rerender } = renderHook(
      ({ key }) => SavedData.useLoaded(key, load),
      { initialProps: { key: "a" } },
    );
    await waitFor(() => expect(result.current.value).toBe(1));
    load.mockRejectedValueOnce(new Error("no answer"));
    rerender({ key: "b" });
    await waitFor(() => expect(result.current.error?.message).toBe("no answer"));
    expect(result.current.value).toBeUndefined();
    expect(result.current.last).toBe(1);
  });

  it("should keep the last answer when a refresh fails, and go on", async () => {
    let count = 0;
    const load = async () => {
      if (++count === 2) throw new Error("no answer");
      return await Promise.resolve(count);
    };
    const seen: SavedData.Loaded<number>[] = [];
    const { result } = renderHook(() => {
      const loaded = SavedData.useLoaded("a", load, { refresh: REFRESH });
      seen.push(loaded);
      return loaded;
    });
    await waitFor(() => expect(result.current.last).toBeGreaterThan(2));
    expect(result.current.error).toBeUndefined();
    const failed = seen.find(({ error }) => error != null);
    expect(failed).toMatchObject({ value: 1, last: 1, current: true });
  });

  it("should keep the answer when the load for a new revision fails", async () => {
    const load = vi.fn(async () => await Promise.resolve(1));
    const { result, rerender } = renderHook(
      ({ revision }) => SavedData.useLoaded("a", load, { revision }),
      { initialProps: { revision: "1" } },
    );
    await waitFor(() => expect(result.current.value).toBe(1));
    load.mockRejectedValueOnce(new Error("no answer"));
    rerender({ revision: "2" });
    await waitFor(() => expect(result.current.error?.message).toBe("no answer"));
    expect(result.current).toMatchObject({ value: 1, current: true });
  });

  it("should take a newer answer that the caller read", async () => {
    const load = vi.fn(async () => await Promise.resolve(1));
    const { result } = renderHook(() => SavedData.useLoaded("a", load));
    await waitFor(() => expect(result.current.value).toBe(1));
    act(() => result.current.update(2));
    expect(result.current).toMatchObject({ value: 2, last: 2, current: true });
    expect(load).toHaveBeenCalledOnce();
  });

  it("should not take a newer answer for a key that is not the key now", async () => {
    const load = vi.fn(async () => await Promise.resolve(1));
    const { result, rerender } = renderHook(
      ({ key }) => SavedData.useLoaded(key, load),
      { initialProps: { key: "a" } },
    );
    await waitFor(() => expect(result.current.value).toBe(1));
    const { update } = result.current;
    load.mockResolvedValueOnce(5);
    rerender({ key: "b" });
    await waitFor(() => expect(result.current.value).toBe(5));
    act(() => update(2));
    expect(result.current).toMatchObject({ value: 5, last: 5, current: true });
  });

  it("should not keep the answer when the load for a new version fails", async () => {
    const load = vi.fn(async () => await Promise.resolve(1));
    const { result, rerender } = renderHook(
      ({ version }) => SavedData.useLoaded("a", load, { version }),
      { initialProps: { version: "1" } },
    );
    await waitFor(() => expect(result.current.value).toBe(1));
    load.mockRejectedValueOnce(new Error("no answer"));
    rerender({ version: "2" });
    await waitFor(() => expect(result.current.error?.message).toBe("no answer"));
    expect(result.current).toMatchObject({ value: undefined, last: 1, current: false });
  });
});
