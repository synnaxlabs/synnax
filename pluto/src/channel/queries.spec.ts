// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, DataType, project, type Synnax } from "@synnaxlabs/client";
import {
  builtinsFetches,
  createTestClient,
  holdResponses,
  isBuiltinsFetch,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { id, TimeSpan } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const path = Channel.formPath;

const SCROLL_COUNT = 1010;

// Scrolls a channel list of fresh channels to its end, as a channel select does.
const scrollToEnd = async (client: Synnax) => {
  const prefix = `scroll_${id.create()}_`;
  await createTestClient().channels.create(
    Array.from({ length: SCROLL_COUNT }, (_, i) => ({
      name: `${prefix}${i}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );
  const wrapper = await createAsyncSynnaxWrapper({ client });
  const { result } = renderHook(
    () => Channel.useList({ query: { where: { name: { startsWith: prefix } } } }),
    { wrapper },
  );
  for (
    let i = 0;
    i < 40 && !(result.current.answered && result.current.complete);
    i++
  ) {
    act(() => result.current.more());
    await waitFor(() => expect(result.current.variant).toBe("success"));
  }
  return { length: result.current.data.length, complete: result.current.complete };
};

/** The message of the status that the Core writes to a calculation that fails. */
const FAILED = "Failed to compile calculation";

/**
 * Deletes the input of a calculated channel, so the Core writes an error status to its
 * calculation, and waits until a client with nothing cached reads the status.
 */
const breakCalculation = async (
  client: Synnax,
  calc: channel.Channel,
  source: channel.Channel,
): Promise<void> => {
  await client.channels.delete(source.key);
  await expect
    .poll(
      async () =>
        (
          await createTestClient().channels.retrieve({
            where: { key: { in: [calc.key] } },
            includeStatus: true,
          })
        )[0].status?.message,
      { interval: 200 },
    )
    .toBe(FAILED);
};

describe("useList with the built-in keys", () => {
  it("should scroll to the end once the built-in keys arrived", async () => {
    const client = createTestClient();
    const send = spyOnSend(client);
    await client.connect();
    await waitForStreamLive(client.connection);
    await expect.poll(() => builtinsFetches(send).length).toBeGreaterThan(0);
    await builtinsFetches(send)[0];
    expect(await scrollToEnd(client)).toEqual({ length: SCROLL_COUNT, complete: true });
  }, 60000);

  it("should scroll to the end before the built-in keys arrive", async () => {
    const client = createTestClient();
    holdResponses(client, isBuiltinsFetch);
    await client.connect();
    await waitForStreamLive(client.connection);
    expect(await scrollToEnd(client)).toEqual({ length: SCROLL_COUNT, complete: true });
  }, 60000);
});

describe("queries", () => {
  let controller: AbortController;
  const client = createTestClient();
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });
  beforeEach(() => {
    controller = new AbortController();
  });
  afterEach(() => {
    controller.abort();
  });

  describe("useList", () => {
    it("should leave out built-in channels unless the query sets where.builtin", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const name = { in: [ch.name, project.ACTION_CHANNEL_NAME] };
      const { result } = renderHook(
        () => ({
          visible: Channel.useList({ query: { where: { name } } }),
          builtin: Channel.useList({
            query: { where: { name, builtin: { eq: true } } },
          }),
        }),
        { wrapper },
      );
      act(() => {
        result.current.visible.more();
        result.current.builtin.more();
      });
      await waitFor(() => {
        expect(result.current.visible.data).toEqual([ch.key]);
        expect(result.current.builtin.data.length).toBeGreaterThan(0);
      });
      expect(result.current.builtin.data).not.toContain(ch.key);
    });
  });

  describe("useResultCountLimited", () => {
    // Other specs change channels on the same Core, so compare with a fresh count.
    const expectCount = async (data: number | undefined) =>
      expect(data).toBe(await client.channels.countLimited());

    const createIndex = async () =>
      await client.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });

    it("should fetch the count again when a channel is created or deleted", async () => {
      const { result } = renderHook(() => Channel.useResultCountLimited(), { wrapper });
      await waitFor(async () => await expectCount(result.current.data));
      const ch = await createIndex();
      await waitFor(async () => await expectCount(result.current.data));
      await client.channels.delete(ch.key);
      await waitFor(async () => await expectCount(result.current.data));
    });

    it("should fetch the count again on a new mount", async () => {
      const first = renderHook(() => Channel.useResultCountLimited(), { wrapper });
      await waitFor(async () => await expectCount(first.result.current.data));
      first.unmount();
      await createIndex();
      const { result } = renderHook(() => Channel.useResultCountLimited(), { wrapper });
      await waitFor(async () => await expectCount(result.current.data));
    });
  });

  describe("useForm", () => {
    it("should create a new virtual channel", async () => {
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });
      const name = id.create();

      act(() => {
        result.current.form.set(path.name, name);
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
        result.current.form.set(path.virtual, true);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual(name);
        expect(result.current.form.value().dataType).toEqual(
          DataType.FLOAT32.toString(),
        );
        expect(result.current.form.value().virtual).toBe(true);
        expect(result.current.form.value().key).toBeDefined();
        expect(result.current.form.value().key).toBeGreaterThan(0);
      });
    });

    it("should create a new index channel", async () => {
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      const name = id.create();
      act(() => {
        result.current.form.set(path.name, name);
        result.current.form.set(path.dataType, DataType.TIMESTAMP.toString());
        result.current.form.set(path.isIndex, true);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual(name);
        expect(result.current.form.value().dataType).toEqual(
          DataType.TIMESTAMP.toString(),
        );
        expect(result.current.form.value().isIndex).toBe(true);
        expect(result.current.form.value().key).toBeDefined();
        expect(result.current.form.value().key).toBeGreaterThan(0);
      });
    });

    it("should create a new data channel with index", async () => {
      const indexChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });

      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      const name = id.create();
      act(() => {
        result.current.form.set(path.name, name);
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
        result.current.form.set(path.index, indexChannel.key);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual(name);
        expect(result.current.form.value().dataType).toEqual(
          DataType.FLOAT32.toString(),
        );
        expect(result.current.form.value().index).toEqual(indexChannel.key);
        expect(result.current.form.value().key).toBeDefined();
        expect(result.current.form.value().key).toBeGreaterThan(0);
      });
    });

    it("should retrieve an existing channel and leave its name on save", async () => {
      const name = id.create();
      const existingChannel = await client.channels.create({
        name,
        dataType: DataType.FLOAT64,
        virtual: true,
      });

      const { result } = renderHook(
        () => Channel.useForm({ query: { key: existingChannel.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));

      expect(result.current.form.value().name).toEqual(name);
      expect(result.current.form.value().dataType).toEqual(DataType.FLOAT64.toString());
      expect(result.current.form.value().virtual).toBe(true);

      act(() => {
        result.current.form.set(path.name, id.create());
      });
      await act(async () => {
        await result.current.saveAsync({ signal: controller.signal });
      });
      expect(result.current.variant).toEqual("success");
      // The caller renames the channel apart, through a plan of what it changes.
      const stored = await client.channels.retrieve(existingChannel.key);
      expect(stored.name).toEqual(name);
    });

    it("should update form when channel is updated externally", async () => {
      const name = id.create();
      const testChannel = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
      });

      const { result } = renderHook(
        () => {
          const form = Channel.useForm({ query: { key: testChannel.key } });
          const rename = Channel.useRename();
          return { form, rename };
        },
        { wrapper },
      );
      await waitFor(() => expect(result.current.form.variant).toEqual("success"));
      expect(result.current.form.form.value().name).toEqual(testChannel.name);

      const updatedName = id.create();
      await act(async () => {
        await result.current.rename.updateAsync({
          key: testChannel.key,
          name: updatedName,
        });
      });

      await waitFor(() => {
        expect(result.current.form.form.value().name).toEqual(updatedName);
      });
    });

    it("should handle form with default values", async () => {
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      expect(result.current.form.value().name).toEqual("");
      expect(result.current.form.value().dataType).toEqual(DataType.FLOAT32.toString());
      expect(result.current.form.value().virtual).toBe(false);
      expect(result.current.form.value().isIndex).toBe(false);
      expect(result.current.form.value().index).toEqual(0);
    });

    it("should validate that index channels have timestamp data type", async () => {
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, id.create());
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
        result.current.form.set(path.isIndex, true);
      });

      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(path.dataType).status.message).toContain(
        "Index channel must have data type TIMESTAMP",
      );
    });

    it("should validate that data channels have an index or are virtual", async () => {
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, id.create());
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
        result.current.form.set(path.isIndex, false);
        result.current.form.set(path.index, 0);
        result.current.form.set(path.virtual, false);
      });

      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(path.index).status.message).toContain(
        "Data channel must have an index",
      );
    });

    it("should validate that name cannot be empty", async () => {
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, "");
        result.current.form.set(path.virtual, true);
      });

      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(path.name).status.message).toContain(
        "Name is required",
      );
    });

    it("should accept valid names with letters, digits, and underscores", async () => {
      const indexChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.TIMESTAMP,
        isIndex: true,
      });

      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, "sensor_temp_123");
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
        result.current.form.set(path.index, indexChannel.key);
      });

      expect(result.current.form.validate()).toBe(true);
      expect(result.current.form.get(path.name).status.variant).not.toBe("error");
    });
  });

  describe("use", () => {
    it("should retrieve a channel by key", async () => {
      const name = id.create();
      const ch = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { result } = await renderHookSuspended(() => Channel.use({ key: ch.key }), {
        wrapper,
      });
      await waitFor(() => expect(result.current).not.toBeNull());
      expect(result.current?.key).toEqual(ch.key);
      expect(result.current?.name).toEqual(name);
    });

    it("should update when channel is renamed", async () => {
      const name = id.create();
      const ch = await client.channels.create({
        name,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { result } = await renderHookSuspended(
        () => {
          const retrieve = Channel.use({ key: ch.key });
          const rename = Channel.useRename();
          return { retrieve, rename };
        },
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());
      expect(result.current.retrieve?.name).toEqual(name);

      const updatedName = id.create();

      await act(async () => {
        await result.current.rename.updateAsync({
          key: ch.key,
          name: updatedName,
        });
      });
      await waitFor(() => {
        expect(result.current.retrieve?.name).toEqual(updatedName);
      });
    });

    const createCalculated = async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const calc = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name} * 2`,
      });
      return { calc, source };
    };

    it("should retrieve a calculated channel with its error status", async () => {
      const { calc, source } = await createCalculated();
      await breakCalculation(client, calc, source);
      const { result } = await renderHookSuspended(
        () => Channel.use({ key: calc.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => {
        expect(result.current).not.toBeNull();
        expect(result.current?.status?.variant).toEqual("error");
        expect(result.current?.status?.message).toEqual(FAILED);
      });
    });

    it("should retrieve a calculated channel without a status", async () => {
      const { calc } = await createCalculated();
      const { result } = await renderHookSuspended(
        () => Channel.use({ key: calc.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());
      expect(result.current?.status).toBeUndefined();
    });

    it("should react to status changes on a calculated channel", async () => {
      const { calc, source } = await createCalculated();
      const { result } = await renderHookSuspended(
        () => Channel.use({ key: calc.key }),
        {
          wrapper,
        },
      );
      await waitFor(() => expect(result.current).not.toBeNull());
      expect(result.current?.status).toBeUndefined();

      // The Core writes an error status to the calculation once its input is gone.
      await act(async () => {
        await client.channels.delete(source.key);
      });
      await waitFor(() => {
        expect(result.current?.status?.variant).toEqual("error");
        expect(result.current?.status?.message).toEqual(FAILED);
      });
    });

    describe("calculated channel cached without a status", () => {
      const createCalculatedWithStatus = async () => {
        const { calc, source } = await createCalculated();
        await breakCalculation(client, calc, source);
        return calc;
      };

      it("should fetch the status after a status-free fetch", async () => {
        const calc = await createCalculatedWithStatus();
        const local = createTestClient();
        await local.channels.retrieve([calc.key]);
        const { result } = await renderHookSuspended(
          () => Channel.use({ key: calc.key }),
          { wrapper: await createAsyncSynnaxWrapper({ client: local }) },
        );
        expect(result.current?.status?.message).toEqual(FAILED);
      });

      it("should fetch the status after a channel arrives on the stream", async () => {
        const calc = await createCalculatedWithStatus();
        const local = createTestClient();
        await local.connect();
        await waitForStreamLive(local.connection);
        const name = id.create();
        await client.channels.rename(calc.key, name);
        await waitFor(() =>
          expect(local.channels.store.get(calc.key)?.name).toBe(name),
        );
        const { result } = await renderHookSuspended(
          () => Channel.use({ key: calc.key }),
          { wrapper: await createAsyncSynnaxWrapper({ client: local }) },
        );
        expect(result.current?.status?.message).toEqual(FAILED);
      });

      it("should fetch the status for a subscriber with no fetch", async () => {
        const calc = await createCalculatedWithStatus();
        const local = createTestClient();
        await local.channels.retrieve([calc.key]);
        const seen: (channel.Status | undefined)[] = [];
        const { result } = renderHook(
          () => {
            const res = Channel.useResult({ key: calc.key });
            if (res.data != null) seen.push(res.data.status);
            return res;
          },
          { wrapper: await createAsyncSynnaxWrapper({ client: local }) },
        );
        await waitFor(() =>
          expect(result.current.data?.status?.message).toEqual(FAILED),
        );
        expect(seen.every((status) => status != null)).toBe(true);
      });

      it("should fetch once when the channel has no status row", async () => {
        const { calc } = await createCalculated();
        const local = createTestClient();
        await local.channels.retrieve([calc.key]);
        const localWrapper = await createAsyncSynnaxWrapper({ client: local });
        const send = spyOnSend(local);
        const mount = async () =>
          await renderHookSuspended(() => Channel.use({ key: calc.key }), {
            wrapper: localWrapper,
          });
        const first = await mount();
        expect(first.result.current?.status).toBeUndefined();
        first.unmount();
        const second = await mount();
        expect(second.result.current?.key).toEqual(calc.key);
        expect(
          send.mock.calls.filter(([target]) => target === "/channel/retrieve"),
        ).toEqual([]);
        expect(
          send.mock.calls.filter(([target]) => target === "/status/retrieve"),
        ).toHaveLength(1);
      });

      it("should not fetch for plain channels", async () => {
        const plain = await Promise.all(
          [0, 1, 2].map(
            async () =>
              await client.channels.create({
                name: id.create(),
                dataType: DataType.FLOAT32,
                virtual: true,
              }),
          ),
        );
        const local = createTestClient();
        await local.channels.retrieve(plain.map(({ key }) => key));
        const localWrapper = await createAsyncSynnaxWrapper({ client: local });
        const send = spyOnSend(local);
        const { result } = renderHook(
          () => plain.map(({ key }) => Channel.use({ key })),
          { wrapper: localWrapper },
        );
        expect(result.current.map((ch) => ch?.key)).toEqual(
          plain.map(({ key }) => key),
        );
        const unaryTargets = send.mock.calls.map(([target]) => target);
        expect(unaryTargets).not.toContain("/channel/retrieve");
        expect(unaryTargets).not.toContain("/status/retrieve");
      });
    });
  });

  describe("useSetDescription", () => {
    const createVirtual = async () =>
      await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        description: "Old text",
      });

    it("should store the description without its outer white space", async () => {
      const ch = await createVirtual();
      const { result } = renderHook(() => Channel.useSetDescription(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: ch.key, description: " Inlet \n" });
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.channels.retrieve(ch.key)).description).toEqual("Inlet");
    });

    it("should remove the description when it is empty", async () => {
      const ch = await createVirtual();
      const { result } = renderHook(() => Channel.useSetDescription(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: ch.key, description: "   " });
      });
      expect((await client.channels.retrieve(ch.key)).description).toEqual("");
    });

    it("should refuse a description past the cap and keep the stored one", async () => {
      const ch = await createVirtual();
      const { result } = renderHook(() => Channel.useSetDescription(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          key: ch.key,
          description: "a".repeat(1025),
        });
      });
      expect(result.current.variant).toEqual("error");
      expect((await client.channels.retrieve(ch.key)).description).toEqual("Old text");
    });
  });

  describe("useResultKind", () => {
    it("should read the icon and flags of a channel and keep them across a rename", async () => {
      const ch = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { result } = renderHook(
        () => ({
          kind: Channel.useResultKind({ key: ch.key }),
          name: Channel.useResultName({ key: ch.key }),
        }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current.kind.data).toEqual({
          icon: Channel.resolveIcon(ch.payload),
          builtin: false,
          virtual: true,
        }),
      );
      const before = result.current.kind.data;
      const name = id.create();
      await act(async () => {
        await client.channels.rename(ch.key, name);
      });
      await waitFor(() => expect(result.current.name.data).toEqual(name));
      expect(result.current.kind.data).toBe(before);
    });
  });

  describe("useResultList", () => {
    it("should search channels and follow a new match", async () => {
      const token = `rl${id.create()}`;
      const first = await client.channels.create({
        name: `${token}_a`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { result } = renderHook(
        () => Channel.useResultList({ searchTerm: token, limit: 10 }),
        { wrapper },
      );
      await waitFor(() =>
        expect(result.current.data?.map((c) => c.key)).toEqual([first.key]),
      );
      const second = await client.channels.create({
        name: `${token}_b`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      await waitFor(() =>
        expect(result.current.data?.map((c) => c.key).sort()).toEqual(
          [first.key, second.key].sort(),
        ),
      );
    });
  });

  describe("useMultiple", () => {
    it("should retrieve multiple channels by keys", async () => {
      const ch1 = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const ch2 = await client.channels.create({
        name: id.create(),
        dataType: DataType.INT32,
        virtual: true,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useMultiple({ where: { key: { in: [ch1.key, ch2.key] } } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current).not.toBeNull());
      expect(result.current).toHaveLength(2);
      expect(result.current?.map((c) => c.key)).toContain(ch1.key);
      expect(result.current?.map((c) => c.key)).toContain(ch2.key);
    });

    it("should fetch the authoritative answer when only part of it is cached", async () => {
      const ch1 = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      // A second client creates ch2 so this client's record store holds only ch1: a
      // cached partial answer must not suppress the fetch of the full one.
      const ch2 = await createTestClient().channels.create({
        name: id.create(),
        dataType: DataType.INT32,
        virtual: true,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useMultiple({ where: { key: { in: [ch1.key, ch2.key] } } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current).toHaveLength(2));
    });

    it("should update when a channel in the list is renamed", async () => {
      const ch1 = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const orig2 = id.create();
      const ch2 = await client.channels.create({
        name: orig2,
        dataType: DataType.INT64,
        virtual: true,
      });
      const { result } = await renderHookSuspended(
        () => {
          const retrieve = Channel.useMultiple({
            where: { key: { in: [ch1.key, ch2.key] } },
          });
          const rename = Channel.useRename();
          return { retrieve, rename };
        },
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());

      const renamed1 = id.create();

      await act(async () => {
        await result.current.rename.updateAsync({
          key: ch1.key,
          name: renamed1,
        });
      });
      await waitFor(() => {
        const updated = result.current.retrieve?.find((c) => c.key === ch1.key);
        expect(updated?.name).toEqual(renamed1);
      });
      const unchanged = result.current.retrieve?.find((c) => c.key === ch2.key);
      expect(unchanged?.name).toEqual(orig2);
    });
  });

  describe("useCalculatedForm", () => {
    it("should create a new calculated channel", async () => {
      const sourceChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });

      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });

      const calculatedName = id.create();

      act(() => {
        result.current.form.set(path.name, calculatedName);
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
        result.current.form.set(path.virtual, true);
        result.current.form.set(path.expression, `return ${sourceChannel.name} * 2`);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().name).toEqual(calculatedName);
        expect(result.current.form.value().expression).toEqual(
          `return ${sourceChannel.name} * 2`,
        );
        expect(result.current.form.value().key).toBeDefined();
        expect(result.current.form.value().key).toBeGreaterThan(0);
      });
    });

    it("should retrieve and edit existing calculated channel", async () => {
      const sourceChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });

      const existingName = id.create();
      const existingCalculated = await client.channels.create({
        name: existingName,
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${sourceChannel.name} + 1`,
      });

      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: existingCalculated.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));

      expect(result.current.form.value().name).toEqual(existingName);
      expect(result.current.form.value().expression).toEqual(
        `return ${sourceChannel.name} + 1`,
      );
      expect(result.current.form.value().operations).toEqual([
        { type: "none", resetChannel: 0, duration: TimeSpan.ZERO },
      ]);

      act(() => {
        result.current.form.set(path.expression, `return ${sourceChannel.name} * 3`);
        result.current.save({ signal: controller.signal });
      });

      await waitFor(async () => {
        expect(result.current.form.value().expression).toEqual(
          `return ${sourceChannel.name} * 3`,
        );
        const stored = await client.channels.retrieve(existingCalculated.key);
        expect(stored.expression).toEqual(`return ${sourceChannel.name} * 3`);
      });
    });

    it("should save new operations of a calculated channel and leave its name", async () => {
      const sourceChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const resetChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      const existing = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${sourceChannel.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: existing.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const name = id.create();
      const operations: channel.Operation[] = [
        { type: "avg", resetChannel: resetChannel.key, duration: TimeSpan.seconds(5) },
      ];
      act(() => {
        result.current.form.set(path.name, name);
        result.current.form.set(path.operations, operations);
      });
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.variant).toEqual("success");
      await waitFor(async () => {
        const stored = await client.channels.retrieve(existing.key);
        expect(stored.operations).toEqual(operations);
        expect(stored.expression).toEqual(`return ${sourceChannel.name}`);
        // The caller renames the channel apart, through a plan of what it changes.
        expect(stored.name).toEqual(existing.name);
      });
    });

    it("should refuse a save over a changed expression and show the stored one", async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const existing = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name}`,
      });
      const key = existing.payload.calculation;
      if (key == null) throw new Error("the test user cannot retrieve the calculation");
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: existing.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(path.expression, `return ${source.name} * 3`));
      const remote = `return ${source.name} * 5`;
      await createTestClient().calculations.setExpression(key, remote);
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      expect(result.current.variant).toEqual("error");
      expect(result.current.form.value().expression).toEqual(remote);
      const edited = `return ${source.name} * 7`;
      act(() => result.current.form.set(path.expression, edited));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().channels.retrieve(existing.key);
      expect(stored.expression).toEqual(edited);
    });

    it("should save no calculation edit when the Core refuses the expression", async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const reset = await client.channels.create({
        name: id.create(),
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      const existing = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: existing.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const operations: channel.Operation[] = [
        { type: "avg", resetChannel: reset.key, duration: TimeSpan.seconds(5) },
      ];
      act(() => {
        result.current.form.set(path.expression, `return ${id.create()} * 3`);
        result.current.form.set(path.operations, operations);
      });
      const before = await createTestClient().channels.retrieve(existing.key);
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      const refused = await createTestClient().channels.retrieve(existing.key);
      expect(refused.expression).toEqual(`return ${source.name}`);
      expect(refused.operations).toEqual(before.operations);
      const edited = `return ${source.name} * 7`;
      act(() => result.current.form.set(path.expression, edited));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().channels.retrieve(existing.key);
      expect(stored.expression).toEqual(edited);
      expect(stored.operations).toEqual(operations);
    });

    it("should save an edited description of a calculated channel", async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const existing = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: existing.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(path.description, "  Twice the source \n"));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.channels.retrieve(existing.key)).description).toEqual(
        "Twice the source",
      );
    });

    it("should save a description and an expression edited together", async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const existing = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: existing.key } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const edited = `return ${source.name} * 3`;
      act(() => {
        result.current.form.set(path.description, "Three times the source");
        result.current.form.set(path.expression, edited);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().channels.retrieve(existing.key);
      expect(stored.description).toEqual("Three times the source");
      expect(stored.expression).toEqual(edited);
    });

    it("should refuse a description past the cap at its field", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(path.name, id.create());
        result.current.form.set(path.expression, "return 1");
        result.current.form.set(path.description, "a".repeat(1025));
      });
      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(path.description).status.message).toEqual(
        "Description must be at most 1024 characters long",
      );
    });

    it("should validate that expression is not empty", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, id.create());
        result.current.form.set(path.expression, "");
      });

      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(path.expression).status.message).toContain(
        "Expression must contain a return statement",
      );
    });

    it("should validate that expression contains return statement", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, id.create());
        result.current.form.set(path.expression, "sourceChannel * 2");
      });

      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(path.expression).status.message).toContain(
        "Expression must contain a return statement",
      );
    });

    it("should handle form with default values", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });

      expect(result.current.form.value().name).toEqual("");
      expect(result.current.form.value().expression).toEqual("");
      expect(result.current.form.value().dataType).toEqual(DataType.FLOAT32.toString());
      expect(result.current.form.value().virtual).toBe(false);
    });

    it("should update form when calculated channel is updated externally", async () => {
      const sourceChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });

      const testCalculated = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        expression: `return ${sourceChannel.name}`,
      });

      const { result } = await renderHookSuspended(
        () => {
          const form = Channel.useCalculatedForm({
            query: { key: testCalculated.key },
          });
          const rename = Channel.useRename();
          return { form, rename };
        },
        { wrapper },
      );
      await waitFor(() => {
        expect(result.current.form.variant).toEqual("success");
      });
      expect(result.current.form.form.value().name).toEqual(testCalculated.name);

      const updatedName = id.create();
      await act(async () => {
        await result.current.rename.updateAsync({
          key: testCalculated.key,
          name: updatedName,
        });
      });

      await waitFor(() => {
        expect(result.current.form.form.value().name).toEqual(updatedName);
      });
    });
  });
});
