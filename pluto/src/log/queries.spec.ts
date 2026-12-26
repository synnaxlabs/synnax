// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, NotFoundError, query } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id, uuid } from "@synnaxlabs/x";
import { act, render, renderHook, waitFor } from "@testing-library/react";
import {
  createElement,
  type FC,
  type PropsWithChildren,
  type ReactElement,
  Suspense,
} from "react";
import { assert, beforeEach, describe, expect, it } from "vitest";

import { Log } from "@/log";
import {
  createAsyncSynnaxWrapper,
  expectMultiple,
  expectMultipleRename,
  renderHookSuspended,
} from "@/testutil";

const client = createTestClient();

// The Core refuses a log entry for a channel it does not hold.
const CHANNELS = new Map(
  await Promise.all(
    [1, 2, 3, 7].map(
      async (n) =>
        [
          n,
          (
            await client.channels.create({
              name: `log_${n}_${uuid.create().replace(/-/g, "_")}`,
              dataType: "float32",
              virtual: true,
            })
          ).key,
        ] as const,
    ),
  ),
);

const ch = (n: number): number => {
  const key = CHANNELS.get(n);
  if (key == null) throw new Error(`no channel stands for ${n}`);
  return key;
};

const entry = (
  channel: number,
  overrides: Partial<log.ChannelEntry> = {},
): log.ChannelEntry => log.channelEntryZ.parse({ channel, ...overrides });

describe("log queries", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  const createLog = async (overrides: Partial<log.New> = {}): Promise<log.Log> => {
    const proj = await client.projects.create({
      name: `log_ws_${uuid.create()}`,
    });
    return await client.logs.create({
      project: proj.key,
      name: "test_log",
      ...overrides,
    });
  };

  const loadAndSelect = async <T>(
    key: log.Key,
    hook: () => T,
  ): Promise<ReturnType<typeof renderHook<T, unknown>>> => {
    const retrieve = await renderHookSuspended(() => Log.use({ key }), {
      wrapper,
    });
    await waitFor(() => expect(retrieve.result.current).toBeDefined());
    return renderHook(hook, { wrapper });
  };

  const loadAndCount = async <T>(key: log.Key, hook: () => T) => {
    const retrieve = await renderHookSuspended(() => Log.use({ key }), {
      wrapper,
    });
    await waitFor(() => expect(retrieve.result.current).toBeDefined());
    let renderCount = 0;
    const { result } = renderHook(
      () => {
        renderCount++;
        return hook();
      },
      { wrapper },
    );
    return { result, renderCount: () => renderCount };
  };

  describe("selectors", () => {
    it("useName reads the name", async () => {
      const created = await createLog({ name: "Sensors" });
      const { result } = await loadAndSelect(created.key, () =>
        Log.useName({ key: created.key }),
      );
      expect(result.current).toBe("Sensors");
    });

    it("useChannels reads the channel entries", async () => {
      const created = await createLog({ channels: [entry(ch(1)), entry(ch(2))] });
      const { result } = await loadAndSelect(created.key, () =>
        Log.useChannels({ key: created.key }),
      );
      expect(result.current.map((e) => e.channel)).toEqual([ch(1), ch(2)]);
    });

    it("useChannelKeys reads the ordered keys", async () => {
      const created = await createLog({ channels: [entry(ch(3)), entry(ch(7))] });
      const { result } = await loadAndSelect(created.key, () =>
        Log.useChannelKeys({ key: created.key }),
      );
      expect(result.current).toEqual([ch(3), ch(7)]);
    });

    it("useChannelEntry reads a single entry", async () => {
      const created = await createLog({
        channels: [entry(ch(1)), entry(ch(2), { alias: "pressure" })],
      });
      const { result } = await loadAndSelect(created.key, () =>
        Log.useChannelEntry({ key: created.key, channel: ch(2) }),
      );
      expect(result.current?.alias).toBe("pressure");
    });

    it("useChannelEntry returns null when the channel is absent", async () => {
      const created = await createLog({ channels: [entry(ch(1))] });
      const { result } = await loadAndSelect(created.key, () =>
        Log.useChannelEntry({ key: created.key, channel: 99 }),
      );
      expect(result.current).toBeNull();
    });

    it("reads the display-config scalars", async () => {
      const created = await createLog({
        timestampPrecision: 3,
        channelNamesHidden: true,
        timestampsHidden: true,
        timeZone: "UTC",
      });
      const { result } = await loadAndSelect(created.key, () => ({
        precision: Log.useTimestampPrecision({ key: created.key }),
        names: Log.useIsHidingChannelNames({ key: created.key }),
        receipt: Log.useIsHidingTimestamps({ key: created.key }),
        timeZone: Log.useTimeZone({ key: created.key }),
      }));
      expect(result.current.precision).toBe(3);
      expect(result.current.names).toBe(true);
      expect(result.current.receipt).toBe(true);
      expect(result.current.timeZone).toBe("UTC");
    });
  });

  describe("memoization / reference stability", () => {
    it("useChannelKeys keeps a stable reference when only config changes", async () => {
      const created = await createLog({ channels: [entry(ch(1)), entry(ch(2))] });
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        keys: Log.useChannelKeys({ key: created.key }),
        dispatch: Log.useDispatch(),
      }));
      const first = result.current.keys;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [log.setChannelEntry({ entry: entry(ch(1), { alias: "x" }) })],
        });
      });
      expect(result.current.keys).toBe(first);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useChannelKeys yields a new value when the key set changes", async () => {
      const created = await createLog({ channels: [entry(ch(1)), entry(ch(2))] });
      const { result } = await loadAndSelect(created.key, () => ({
        keys: Log.useChannelKeys({ key: created.key }),
        dispatch: Log.useDispatch(),
      }));
      const first = result.current.keys;
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [log.addChannel({ channel: ch(3) })],
        });
      });
      await waitFor(() => {
        expect(result.current.keys).not.toBe(first);
        expect(result.current.keys).toEqual([ch(1), ch(2), ch(3)]);
      });
    });

    it("useChannelEntry keeps a stable reference when its entry object is unchanged", async () => {
      const created = await createLog({
        channels: [entry(ch(1)), entry(ch(2), { alias: "shared" })],
      });
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        entry: Log.useChannelEntry({ key: created.key, channel: ch(2) }),
        dispatch: Log.useDispatch(),
      }));
      const first = result.current.entry;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [log.setChannelEntry({ entry: entry(ch(1), { alias: "y" }) })],
        });
      });
      expect(result.current.entry).toBe(first);
      expect(renderCount()).toEqual(countBefore);
    });

    it("useTimestampPrecision is stable across unrelated edits", async () => {
      const created = await createLog({ timestampPrecision: 2 });
      const { result, renderCount } = await loadAndCount(created.key, () => ({
        precision: Log.useTimestampPrecision({ key: created.key }),
        dispatch: Log.useDispatch(),
      }));
      const first = result.current.precision;
      const countBefore = renderCount();
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [log.setChannelNamesHidden({ channelNamesHidden: true })],
        });
      });
      expect(result.current.precision).toBe(first);
      expect(renderCount()).toEqual(countBefore);
    });
  });

  describe("use", () => {
    it("should retrieve a log by key", async () => {
      const created = await createLog({ name: "retrieve_test" });
      const { result } = await renderHookSuspended(
        () => Log.use({ key: created.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());
      expect(result.current?.key).toEqual(created.key);
      expect(result.current?.name).toEqual("retrieve_test");
    });

    it("should cache retrieved logs", async () => {
      const created = await createLog({ name: "cached_log" });
      const { result: r1 } = await renderHookSuspended(
        () => Log.use({ key: created.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(r1.current).not.toBeNull());
      const { result: r2 } = await renderHookSuspended(
        () => Log.use({ key: created.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(r2.current).not.toBeNull());
      expect(r2.current).toEqual(r1.current);
    });

    it("resolves synchronously without suspending when already in the store", async () => {
      const created = await createLog({ name: "fastpath_log" });
      // Warm the Flux store through the production retrieve path.
      const warm = await renderHookSuspended(() => Log.use({ key: created.key }), {
        wrapper,
      });
      await waitFor(() => expect(warm.result.current).toBeDefined());

      const Display = (): ReactElement => {
        const log = Log.use({ key: created.key });
        return createElement("span", { "data-testid": "name" }, log.name);
      };
      let utils!: ReturnType<typeof render>;
      await act(async () => {
        utils = render(
          createElement(
            wrapper,
            null,
            createElement(
              Suspense,
              { fallback: createElement("span", { "data-testid": "fallback" }) },
              createElement(Display),
            ),
          ),
        );
      });
      expect(utils.queryByTestId("fallback")).toBeNull();
      expect(utils.queryByTestId("name")?.textContent).toBe("fastpath_log");
    });
  });

  describe("useMultiple", () => {
    it("should retrieve the logs with the keys", async () => {
      const [a, b] = await Promise.all([createLog(), createLog()]);
      await expectMultiple(Log.useMultiple, [a.key, b.key], wrapper);
    });

    it("should update when one of the logs is renamed", async () => {
      const [a, b] = await Promise.all([createLog(), createLog()]);
      await expectMultipleRename(
        Log.useMultiple,
        [a.key, b.key],
        async (key, name) => await client.logs.rename(key, name),
        wrapper,
      );
    });
  });

  describe("useCreate", () => {
    it("should create a new log and cache it", async () => {
      const project = await client.projects.create({
        name: `create_project ${id.create()}`,
      });
      const { result } = renderHook(() => Log.useCreate(), { wrapper });
      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({
          key,
          project: project.key,
          name: "created_log",
        });
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.logs.retrieve(key)).name).toEqual("created_log");
      const { result: name } = await loadAndSelect(key, () => Log.useName({ key }));
      expect(name.current).toEqual("created_log");
    });

    it("should number a taken name and cache the stored one", async () => {
      const { key: project } = await client.projects.create({
        name: `taken_project ${id.create()}`,
      });
      await client.logs.create({ name: "taken", project });
      const { result } = renderHook(() => Log.useCreate(), { wrapper });
      const key = uuid.create();
      await act(async () => {
        await result.current.updateAsync({ key, name: "taken", project });
      });
      expect(result.current.data?.name).toEqual("taken (1)");
      const cached = client.logs.watch(key).getCached();
      assert(query.isLive(cached));
      expect(cached.name).toEqual("taken (1)");
    });
  });

  describe("useRename", () => {
    it("should rename a log and update the cache", async () => {
      const created = await createLog({ name: "original_name" });
      const { result } = await renderHookSuspended(
        () => ({
          retrieve: Log.use({ key: created.key }),
          rename: Log.useRename(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());
      await act(async () => {
        await result.current.rename.updateAsync({ key: created.key, name: "renamed" });
      });
      expect((await client.logs.retrieve(created.key)).name).toEqual("renamed");
      await waitFor(() => expect(result.current.retrieve?.name).toEqual("renamed"));
    });
  });

  describe("useDispatch", () => {
    it("should round-trip an action through the server", async () => {
      const created = await createLog({ name: "dispatch_test" });
      const { result } = await renderHookSuspended(
        () => ({
          retrieve: Log.use({ key: created.key }),
          dispatch: Log.useDispatch(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());
      await act(async () => {
        await result.current.dispatch.dispatchAsync({
          key: created.key,
          actions: [log.addChannel({ channel: ch(1) })],
        });
      });
      await waitFor(() =>
        expect(result.current.retrieve?.channels.map((e) => e.channel)).toContain(
          ch(1),
        ),
      );
      const onServer = await client.logs.retrieve(created.key);
      expect(onServer.channels.map((e) => e.channel)).toContain(ch(1));
    });
  });

  describe("useDelete", () => {
    it("should delete a single log", async () => {
      const created = await createLog({ name: "delete_single" });
      const { result } = renderHook(() => Log.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync(created.key);
      });
      expect(result.current.variant).toEqual("success");
      await expect(client.logs.retrieve(created.key)).rejects.toThrow(NotFoundError);
    });

    it("should delete multiple logs", async () => {
      const l1 = await createLog({ name: "delete_multi_1" });
      const l2 = await createLog({ name: "delete_multi_2" });
      const { result } = renderHook(() => Log.useDelete(), { wrapper });
      await act(async () => {
        await result.current.updateAsync([l1.key, l2.key]);
      });
      expect(result.current.variant).toEqual("success");
      await expect(client.logs.retrieve(l1.key)).rejects.toThrow(NotFoundError);
      await expect(client.logs.retrieve(l2.key)).rejects.toThrow(NotFoundError);
    });
  });
});
