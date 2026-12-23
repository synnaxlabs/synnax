// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  access,
  calculation,
  channel,
  DataType,
  framer,
  group,
  PathError,
  project,
  type Synnax,
  user,
  ValidationError,
} from "@synnaxlabs/client";
import {
  builtinsFetches,
  createChannelGroup,
  createTestClient,
  createTestClientWithPolicy,
  holdResponses,
  isBuiltinsFetch,
  newCalculatedChannel,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { id, TimeSpan } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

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

    const createStored = async () =>
      await client.channels.create({ name: id.create(), dataType: DataType.FLOAT64 });

    it("should fetch the count again when a channel is created or deleted", async () => {
      const { result } = renderHook(() => Channel.useResultCountLimited(), { wrapper });
      await waitFor(async () => await expectCount(result.current.data));
      const ch = await createStored();
      await waitFor(async () => await expectCount(result.current.data));
      await client.channels.delete(ch.key);
      await waitFor(async () => await expectCount(result.current.data));
    });

    it("should fetch the count again on a new mount", async () => {
      const first = renderHook(() => Channel.useResultCountLimited(), { wrapper });
      await waitFor(async () => await expectCount(first.result.current.data));
      first.unmount();
      await createStored();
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

    it("should create a channel with no index", async () => {
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, id.create());
        result.current.form.set(path.dataType, DataType.TIMESTAMP.toString());
        result.current.save({ signal: controller.signal });
      });

      await waitFor(() => {
        expect(result.current.form.value().key).toBeGreaterThan(0);
      });
      const created = await client.channels.retrieve(result.current.form.value().key);
      expect(created.isIndex).toBe(false);
      expect(created.index).toBe(0);
      expect(created.virtual).toBe(false);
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
      const { result } = renderHook(() => Channel.useForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(path.name, "sensor_temp_123");
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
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
      expect(result.current.map((ch) => ch?.key)).toEqual(plain.map(({ key }) => key));
      const unaryTargets = send.mock.calls.map(([target]) => target);
      expect(unaryTargets).not.toContain("/channel/retrieve");
      expect(unaryTargets).not.toContain("/status/retrieve");
    });
  });

  describe("useEdit", () => {
    const createVirtual = async () =>
      await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
        description: "Old text",
      });

    it("should store the description without its outer white space", async () => {
      const ch = await createVirtual();
      const { result } = renderHook(() => Channel.useEdit(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: ch.key, description: " Inlet \n" });
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.channels.retrieve(ch.key)).description).toEqual("Inlet");
    });

    it("should remove the description when it is empty", async () => {
      const ch = await createVirtual();
      const { result } = renderHook(() => Channel.useEdit(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key: ch.key, description: "   " });
      });
      expect((await client.channels.retrieve(ch.key)).description).toEqual("");
    });

    it("should refuse a description past the cap and keep the stored one", async () => {
      const ch = await createVirtual();
      const { result } = renderHook(() => Channel.useEdit(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          key: ch.key,
          description: "a".repeat(1025),
        });
      });
      expect(result.current.variant).toEqual("error");
      expect((await client.channels.retrieve(ch.key)).description).toEqual("Old text");
    });

    it("should change the data type and leave the description", async () => {
      const ch = await createVirtual();
      const { result } = renderHook(() => Channel.useEdit(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          key: ch.key,
          dataType: DataType.STRING.toString(),
        });
      });
      expect(result.current.variant).toEqual("success");
      const stored = await client.channels.retrieve(ch.key);
      expect(stored.dataType.equals(DataType.STRING)).toBe(true);
      expect(stored.description).toEqual("Old text");
    });

    it("should change nothing when the Core refuses the data type", async () => {
      const { key } = await newCalculatedChannel(client, "return 1");
      const before = await client.channels.retrieve(key);
      const { result } = renderHook(() => Channel.useEdit(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({
          key,
          description: "New text",
          dataType: DataType.FLOAT32.toString(),
        });
      });
      expect(result.current.variant).toEqual("error");
      const stored = await client.channels.retrieve(key);
      expect(stored.dataType.equals(before.dataType)).toBe(true);
      expect(stored.description).toEqual(before.description);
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

  describe("useResultCalculation", () => {
    it("should read the key of the calculation that writes a channel", async () => {
      const source = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name} * 2`,
      });
      const { result } = renderHook(
        () => ({
          output: Channel.useResultCalculation({ key: calc.output }),
          source: Channel.useResultCalculation({ key: source.key }),
        }),
        { wrapper },
      );
      await waitFor(() => {
        expect(result.current.output.data).toEqual(calc.key);
        expect(result.current.source.variant).toEqual("success");
      });
      expect(result.current.source.data).toBeUndefined();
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
    const cpath = Channel.calculatedFormPath;

    const createSource = async () =>
      await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });

    const storedOf = async (key: calculation.Key) =>
      await createTestClient().calculations.retrieve({ key });

    it("should create a calculation and its output channel", async () => {
      const source = await createSource();
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      const name = id.create();
      const expression = `return ${source.name} * 2`;
      act(() => {
        result.current.form.set(cpath.name, name);
        result.current.form.set(cpath.expression, expression);
        result.current.save({ signal: controller.signal });
      });
      await waitFor(() => expect(result.current.form.value().key).toBeGreaterThan(0));
      const { key, calculation: calcKey } = result.current.form.value();
      if (calcKey == null) throw new Error("the form holds no calculation key");
      const stored = await storedOf(calcKey);
      expect(stored.output).toEqual(key);
      expect(stored.expression).toEqual(expression);
      const output = await client.channels.retrieve(key);
      expect(output.name).toEqual(name);
      expect(output.calculated).toBe(true);
    });

    it("should create a calculated channel with its description", async () => {
      const source = await createSource();
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, `return ${source.name} * 2`);
        result.current.form.set(cpath.description, "  Twice the source \n");
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const { key } = result.current.form.value();
      expect(key).toBeGreaterThan(0);
      const stored = await createTestClient().channels.retrieve(key);
      expect(stored.description).toEqual("Twice the source");
    });

    it("should create the output channel in the group of the form", async () => {
      const source = await createSource();
      const folder = await createChannelGroup(client);
      const { result } = renderHook(
        () =>
          Channel.useCalculatedForm({
            query: null,
            initialValues: {
              ...Channel.ZERO_CALCULATED_FORM_VALUES,
              group: folder.key,
            },
          }),
        { wrapper },
      );
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, `return ${source.name}`);
      });
      await act(async () => {
        await result.current.saveAsync();
      });
      const output = await client.channels.retrieve(result.current.form.value().key);
      expect(output.group).toEqual(folder.key);
    });

    it("should load and save the expression of a calculation", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name} + 1`,
      });
      const output = await client.channels.retrieve(calc.output);
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value()).toMatchObject({
        name: output.name,
        calculation: calc.key,
        expression: `return ${source.name} + 1`,
        operations: [{ type: "none", duration: TimeSpan.ZERO }],
      });
      act(() => result.current.form.set(cpath.expression, `return ${source.name} * 3`));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect((await storedOf(calc.key)).expression).toEqual(
        `return ${source.name} * 3`,
      );
    });

    it("should create a calculation with the primary input of the form", async () => {
      const first = await createSource();
      const second = await createSource();
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(
          cpath.expression,
          `return ${first.name} + ${second.name}`,
        );
        result.current.form.set(cpath.primary, second.key);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const { calculation: calcKey } = result.current.form.value();
      if (calcKey == null) throw new Error("the form holds no calculation key");
      expect((await storedOf(calcKey)).primary).toEqual(second.key);
    });

    it("should load and save the primary input of a calculation", async () => {
      const first = await createSource();
      const second = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${first.name} + ${second.name}`,
        primary: first.key,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value().primary).toEqual(first.key);
      expect(result.current.form.value().reads).toEqual([first.key, second.key]);
      act(() => result.current.form.set(cpath.primary, second.key));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect((await storedOf(calc.key)).primary).toEqual(second.key);
    });

    it("should remove the primary input when the form clears it", async () => {
      const first = await createSource();
      const second = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${first.name} + ${second.name}`,
        primary: second.key,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value().primary).toEqual(second.key);
      act(() => result.current.form.set(cpath.primary, 0));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect((await storedOf(calc.key)).primary).toBeUndefined();
    });

    it("should name no primary input that the form marks as unread, and keep it in the form", async () => {
      const source = await createSource();
      const other = await createSource();
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, `return ${source.name}`);
        result.current.form.set(cpath.primary, other.key);
        result.current.form.set(cpath.primaryUnread, true);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const { calculation: calcKey, primary } = result.current.form.value();
      if (calcKey == null) throw new Error("the form holds no calculation key");
      expect((await storedOf(calcKey)).primary).toBeUndefined();
      expect(primary).toEqual(other.key);
    });

    it("should refuse to create a calculation with a primary input it does not read", async () => {
      const source = await createSource();
      const other = await createSource();
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, `return ${source.name}`);
        result.current.form.set(cpath.primary, other.key);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      expect(result.current.variant).toEqual("error");
      // The error names the path in the form, not in the request.
      expect(result.current.status.description).toMatch(/^primary: /);
      const { status } = result.current;
      if (status.variant !== "error") throw new Error("expected an error status");
      const { cause } = status.details.error;
      expect(PathError.matchExact(cause)).toBe(true);
      expect((cause as PathError).path.slice(0, 1)).toEqual(["calculations"]);
    });

    it("should report a refused create with no field path as the refusal", async () => {
      const local = createTestClient();
      const localWrapper = await createAsyncSynnaxWrapper({ client: local });
      // The Core names no field when it denies an input.
      const refusal = new ValidationError("the calculation reads itself");
      vi.spyOn(local.calculations, "create").mockRejectedValueOnce(
        new PathError(["calculations", "0"], refusal),
      );
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper: localWrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, "return 2");
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      const { status } = result.current;
      if (status.variant !== "error") throw new Error("expected an error status");
      expect(status.description).toMatch(/^the calculation reads itself/);
      expect(status.details.error.message).toEqual(refusal.message);
      expect(PathError.matchExact(status.details.error.cause)).toBe(true);
    });

    it("should refuse a primary input that the expression does not read", async () => {
      const source = await createSource();
      const other = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(cpath.primary, other.key));
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      expect(result.current.variant).toEqual("error");
      expect((await storedOf(calc.key)).primary).toBeUndefined();
    });

    it("should save new operations of a calculated channel and leave its name", async () => {
      const source = await createSource();
      const resetChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      const original = id.create();
      const calc = await client.calculations.create({
        name: original,
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const name = id.create();
      act(() => {
        result.current.form.set(cpath.name, name);
        result.current.form.set(cpath.operations, [
          {
            type: "avg",
            reset: resetChannel.key,
            duration: TimeSpan.seconds(5),
          },
        ]);
      });
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.variant).toEqual("success");
      // The caller renames the channel apart, through a plan of what it changes.
      expect((await client.channels.retrieve(calc.output)).name).toEqual(original);
      const stored = await storedOf(calc.key);
      expect(stored.expression).toEqual(`return ${source.name}`);
      expect(stored.operations).toEqual([
        { type: "avg", reset: resetChannel.key, duration: TimeSpan.seconds(5) },
      ]);
    });

    it("should save a cleared reset channel as a window with no reset", async () => {
      const source = await createSource();
      const reset = await client.channels.create({
        name: id.create(),
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      const window = { type: "avg", duration: TimeSpan.seconds(5) } as const;
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
        operations: [{ ...window, reset: reset.key }],
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value().operations).toEqual([
        { ...window, reset: reset.key },
      ]);
      act(() => result.current.form.set(cpath.operations[0].reset, undefined));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.variant).toEqual("success");
      expect((await storedOf(calc.key)).operations).toStrictEqual([window]);
    });

    it("should save an edit to an operation that the form loaded", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
        operations: [{ type: "avg", duration: TimeSpan.seconds(5) }],
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(cpath.operations[0].type, "max"));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.variant).toEqual("success");
      expect((await storedOf(calc.key)).operations).toEqual([
        { type: "max", duration: TimeSpan.seconds(5) },
      ]);
    });

    it("should show no duration as zero and save zero as no duration", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
        operations: [{ type: "avg" }, { type: "max", duration: TimeSpan.seconds(5) }],
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const duration = () =>
        TimeSpan.z.parse(result.current.form.value().operations[0].duration);
      expect(duration().isZero).toBe(true);
      act(() => result.current.form.set(cpath.operations[1].duration, TimeSpan.ZERO));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect((await storedOf(calc.key)).operations).toEqual([
        { type: "avg" },
        { type: "max" },
      ]);
    });

    it("should keep the operations after the first when it saves an edit", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
        operations: [
          { type: "avg", duration: TimeSpan.seconds(5) },
          { type: "max", duration: TimeSpan.seconds(10) },
        ],
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(cpath.operations[0].type, "min"));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.variant).toEqual("success");
      expect((await storedOf(calc.key)).operations).toEqual([
        { type: "min", duration: TimeSpan.seconds(5) },
        { type: "max", duration: TimeSpan.seconds(10) },
      ]);
    });

    it("should keep the operations after one that a save took out", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
        operations: [
          { type: "avg", duration: TimeSpan.seconds(5) },
          { type: "max", duration: TimeSpan.seconds(10) },
        ],
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const types = () => result.current.form.value().operations.map((op) => op.type);
      act(() => result.current.form.set(cpath.operations[0].type, "none"));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const max = { type: "max", duration: TimeSpan.seconds(10) };
      expect((await storedOf(calc.key)).operations).toEqual([max]);
      expect(types()).toEqual(["none", "max"]);

      act(() => result.current.form.set(cpath.description, "The peak"));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect((await storedOf(calc.key)).operations).toEqual([max]);

      act(() => result.current.form.set(cpath.operations[0].type, "derivative"));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect((await storedOf(calc.key)).operations).toEqual([
        { type: "derivative" },
        max,
      ]);
      expect(types()).toEqual(["derivative", "max"]);
    });

    it("should show a remote change to the operations after a save took one out", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
        operations: [{ type: "derivative" }, { type: "max" }],
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const types = () => result.current.form.value().operations.map((op) => op.type);
      act(() => result.current.form.set(cpath.operations[0].type, "none"));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      await createTestClient().calculations.dispatch(
        calc.key,
        calculation.set({
          path: ["operations"],
          value: [{ type: "min" }],
        }),
      );
      await waitFor(() => expect(types()).toEqual(["min"]));
    });

    it("should save over an expression that another client set during the edit", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const edited = `return ${source.name} * 3`;
      act(() => result.current.form.set(cpath.expression, edited));
      await createTestClient().calculations.setExpression(
        calc.key,
        `return ${source.name} * 5`,
      );
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect((await storedOf(calc.key)).expression).toEqual(edited);
    });

    it("should show a remote change to an untouched expression", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const remote = `return ${source.name} * 9`;
      await createTestClient().calculations.setExpression(calc.key, remote);
      await waitFor(() =>
        expect(result.current.form.value().expression).toEqual(remote),
      );
    });

    it("should save no calculation edit when the Core refuses the expression", async () => {
      const source = await createSource();
      const reset = await client.channels.create({
        name: id.create(),
        dataType: DataType.BOOLEAN,
        virtual: true,
      });
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const window = { type: "avg", duration: TimeSpan.seconds(5) } as const;
      act(() => {
        result.current.form.set(cpath.expression, `return ${id.create()} * 3`);
        result.current.form.set(cpath.operations, [{ ...window, reset: reset.key }]);
      });
      const before = await storedOf(calc.key);
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      const refused = await storedOf(calc.key);
      expect(refused.expression).toEqual(`return ${source.name}`);
      expect(refused.operations).toEqual(before.operations);
      const edited = `return ${source.name} * 7`;
      act(() => result.current.form.set(cpath.expression, edited));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await storedOf(calc.key);
      expect(stored.expression).toEqual(edited);
      expect(stored.operations).toEqual([{ ...window, reset: reset.key }]);
    });

    it("should create a calculated channel with its description for a user who cannot update channels", async () => {
      const creator = await createTestClientWithPolicy(client, [
        {
          name: id.create(),
          objects: [channel.TYPE_RESOURCE_ID, calculation.TYPE_RESOURCE_ID],
          actions: ["create", "retrieve"],
        },
        {
          name: id.create(),
          objects: [
            framer.TYPE_RESOURCE_ID,
            group.TYPE_RESOURCE_ID,
            user.TYPE_RESOURCE_ID,
            access.role.TYPE_RESOURCE_ID,
            access.policy.TYPE_RESOURCE_ID,
          ],
          actions: ["retrieve"],
        },
      ]);
      const creatorWrapper = await createAsyncSynnaxWrapper({ client: creator });
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper: creatorWrapper,
      });
      const name = id.create();
      act(() => {
        result.current.form.set(cpath.name, name);
        result.current.form.set(cpath.expression, "return 2");
        result.current.form.set(cpath.description, "Two");
      });
      let saved = false;
      await act(async () => {
        saved = await result.current.saveAsync();
      });
      const [output] = await client.channels.retrieve({
        where: { name: { eq: name } },
      });
      expect(output.description).toEqual("Two");
      expect(saved).toBe(true);
      expect(result.current.variant).toEqual("success");
    });

    it("should create a calculated channel and its description in one request", async () => {
      const local = createTestClient();
      const send = spyOnSend(local);
      const localWrapper = await createAsyncSynnaxWrapper({ client: local });
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper: localWrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, "return 2");
        result.current.form.set(cpath.description, "Two");
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(requestsTo(send, "/calculation/create")).toHaveLength(1);
      expect(requestsTo(send, "/channel/dispatch")).toHaveLength(0);
    });

    it("should report a refused create as a failed create", async () => {
      const reader = await createTestClientWithPolicy(client, {
        name: id.create(),
        objects: [
          channel.TYPE_RESOURCE_ID,
          calculation.TYPE_RESOURCE_ID,
          framer.TYPE_RESOURCE_ID,
          group.TYPE_RESOURCE_ID,
          user.TYPE_RESOURCE_ID,
          access.role.TYPE_RESOURCE_ID,
          access.policy.TYPE_RESOURCE_ID,
        ],
        actions: ["retrieve"],
      });
      const readerWrapper = await createAsyncSynnaxWrapper({ client: reader });
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper: readerWrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, "return 2");
        result.current.form.set(cpath.description, "Two");
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      expect(result.current.status.message).toEqual(
        "Failed to create calculated channel",
      );
    });

    it("should save an edited description of a calculated channel", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      act(() => result.current.form.set(cpath.description, "  Twice the source \n"));
      await act(async () => {
        await result.current.saveAsync();
      });
      expect(result.current.variant).toEqual("success");
      expect((await client.channels.retrieve(calc.output)).description).toEqual(
        "Twice the source",
      );
    });

    it("should save a description and an expression edited together", async () => {
      const source = await createSource();
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.name}`,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      const edited = `return ${source.name} * 3`;
      act(() => {
        result.current.form.set(cpath.description, "Three times the source");
        result.current.form.set(cpath.expression, edited);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().channels.retrieve(calc.output);
      expect(stored.description).toEqual("Three times the source");
      expect((await storedOf(calc.key)).expression).toEqual(edited);
    });

    it("should refuse a description past the cap at its field", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, "return 1");
        result.current.form.set(cpath.description, "a".repeat(1025));
      });
      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(cpath.description).status.message).toEqual(
        "Description must be at most 1024 characters long",
      );
    });

    it("should validate that expression is not empty", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, "");
      });

      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(cpath.expression).status.message).toContain(
        "Expression must contain a return statement",
      );
    });

    it("should validate that expression contains return statement", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });

      act(() => {
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.expression, "sourceChannel * 2");
      });

      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(cpath.expression).status.message).toContain(
        "Expression must contain a return statement",
      );
    });

    it("should handle form with default values", async () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });

      expect(result.current.form.value()).toEqual(Channel.ZERO_CALCULATED_FORM_VALUES);
    });

    it("should update form when calculated channel is updated externally", async () => {
      const sourceChannel = await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        virtual: true,
      });

      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${sourceChannel.name}`,
      });
      const testCalculated = await client.channels.retrieve(calc.output);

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
