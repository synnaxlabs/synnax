// Copyright 2027 Synnax Labs, Inc.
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
  newVirtualBoolChannel,
  newVirtualChannel,
  requestsTo,
  spyOnSend,
  waitForStreamLive,
} from "@synnaxlabs/client/testutil";
import { control, id, TimeSpan } from "@synnaxlabs/x";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";

import { Channel } from "@/channel";
import { createAsyncSynnaxWrapper, renderHookSuspended } from "@/testutil";

const path = Channel.formPath;

const SCROLL_COUNT = 1010;

// Scrolls a channel list of fresh channels to its end, as a channel select does.
const scrollToEnd = async (client: Synnax) => {
  const prefix = `scroll_${id.create()}_`;
  await createTestClient().channels.create(
    Array.from({ length: SCROLL_COUNT }, (_, i) => ({
      handle: `${prefix}${i}`,
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );
  const wrapper = await createAsyncSynnaxWrapper({ client });
  const { result } = renderHook(
    () => Channel.useList({ query: { where: { handle: { startsWith: prefix } } } }),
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

const AT_CAP = "a".repeat(1024);

// One character to the Core, two UTF-16 units to JavaScript.
const EMOJI = "\u{1F600}";

describe("queries", () => {
  const client = createTestClient();
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
  });

  describe("useList", () => {
    it("should leave out built-in channels unless the query sets where.builtin", async () => {
      const ch = await newVirtualChannel(client);
      const handle = { in: [ch.handle, project.ACTION_CHANNEL_NAME] };
      const { result } = renderHook(
        () => ({
          visible: Channel.useList({ query: { where: { handle } } }),
          builtin: Channel.useList({
            query: { where: { handle, builtin: { eq: true } } },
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

  describe("useResultCountWithin", () => {
    const createIn = async (key: group.Key) =>
      await client.channels.create({
        name: id.create(),
        dataType: DataType.FLOAT32,
        group: key,
      });

    const renderCounts = (...groups: group.Group[]) => {
      const { result } = renderHook(
        () =>
          groups.map(({ key }) => Channel.useResultCountWithin({ group: key }).data),
        { wrapper },
      );
      return async (...counts: number[]) =>
        await waitFor(() => expect(result.current).toEqual(counts), { timeout: 5000 });
    };

    it("should follow the channels of a folder and of the folders in it", async () => {
      const outer = await createChannelGroup(client);
      const inner = await createChannelGroup(client, outer);
      const first = await createIn(inner.key);
      const expectCounts = renderCounts(outer, inner);
      await expectCounts(1, 1);
      await createIn(outer.key);
      await expectCounts(2, 1);
      await client.channels.setGroup([first.key], outer.key);
      await expectCounts(2, 0);
      await client.channels.delete(first.key);
      await expectCounts(1, 0);
    });

    it("should follow a folder that moves with its channels", async () => {
      const [from, to] = [
        await createChannelGroup(client),
        await createChannelGroup(client),
      ];
      const moved = await createChannelGroup(client, from);
      await createIn(moved.key);
      const expectCounts = renderCounts(from, to);
      await expectCounts(1, 0);
      await client.groups.setParent(moved.key, group.resourceID(to.key));
      await expectCounts(0, 1);
    });

    it("should count every folder on screen again in one request", async () => {
      const groups = [
        await createChannelGroup(client),
        await createChannelGroup(client),
      ];
      const expectCounts = renderCounts(...groups);
      await expectCounts(0, 0);
      const send = spyOnSend(client);
      onTestFinished(() => send.mockRestore());
      await createIn(groups[1].key);
      await expectCounts(0, 1);
      const keys = new Set(groups.map(({ key }) => key));
      const requests = requestsTo(send, "/channel/count-within") as {
        within: group.Key[];
      }[];
      requests.forEach(({ within }) =>
        expect(within.filter((key) => keys.has(key))).toHaveLength(2),
      );
    });

    it("should keep counting while changes keep coming", async () => {
      const folder = await createChannelGroup(client);
      const expectCounts = renderCounts(folder);
      await expectCounts(0);
      const busy = await newVirtualChannel(client);
      let done = false;
      const changes = (async () => {
        while (!done) await client.channels.rename(busy.key, id.create());
      })();
      try {
        await createIn(folder.key);
        await expectCounts(1);
      } finally {
        done = true;
        await changes;
      }
    });
  });

  describe("useForm", () => {
    const renderForm = (key?: channel.Key) =>
      renderHook(() => Channel.useForm({ query: key == null ? null : { key } }), {
        wrapper,
      });

    it.each([
      { kind: "virtual", dataType: DataType.FLOAT32, virtual: true },
      { kind: "stored timestamp", dataType: DataType.TIMESTAMP, virtual: false },
    ])("should create a $kind channel", async ({ dataType, virtual }) => {
      const { result } = renderForm();
      const name = id.create();
      act(() => {
        result.current.form.set(path.name, name);
        result.current.form.set(path.dataType, dataType.toString());
        if (virtual) result.current.form.set(path.virtual, true);
        result.current.save();
      });
      await waitFor(() => expect(result.current.form.value().key).toBeGreaterThan(0));
      const values = result.current.form.value();
      expect(values).toMatchObject({ name, dataType: dataType.toString(), virtual });
      const created = await client.channels.retrieve(values.key);
      expect(created.name).toEqual(name);
      expect(created.dataType.equals(dataType)).toBe(true);
      expect(created.virtual).toBe(virtual);
    });

    it.each([
      ["with white space after it", (name: string) => `${name}\n`],
      ["that fits once trimmed", (name: string) => `${name.padEnd(1024, " a")}\n`],
    ])("should create a channel with a name %s", async (_, type) => {
      const typed = type(id.create());
      const { result } = renderForm();
      act(() => {
        result.current.form.set(path.name, typed);
        result.current.form.set(path.virtual, true);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const { key } = result.current.form.value();
      expect((await client.channels.retrieve(key)).name).toEqual(typed.trim());
    });

    it.each([
      ["with white space after it", "short\n", "short"],
      ["that fits once trimmed", `${AT_CAP}\n`, AT_CAP],
    ])("should create a channel with a description %s", async (_, typed, stored) => {
      const { result } = renderForm();
      act(() => {
        result.current.form.set(path.name, id.create());
        result.current.form.set(path.virtual, true);
        result.current.form.set(path.description, typed);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const { key } = result.current.form.value();
      expect((await client.channels.retrieve(key)).description).toEqual(stored);
    });

    it("should show at the name that the handle it gives is taken", async () => {
      const { handle } = await newVirtualChannel(client);
      const { result } = renderForm();
      // The field that shows the name.
      act(() => {
        result.current.form.addFocusHandler(path.name, () => {});
      });
      act(() => {
        result.current.form.set(path.name, handle);
        result.current.form.set(path.virtual, true);
      });
      await act(async () => expect(await result.current.saveAsync()).toBe(false));
      const { status } = result.current.form.get(path.name);
      expect(status.variant).toEqual("error");
      expect(status.message).toContain(`the handle ${handle} already exists`);
    });

    it("should show the handle of a channel with no name and leave the name empty on save", async () => {
      const handle = `h${id.create()}`;
      const { key } = await client.channels.create({
        handle,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const { result } = renderForm(key);
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value().name).toEqual(handle);
      act(() => result.current.form.set(path.concurrency, control.Concurrency.shared));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      const stored = await createTestClient().channels.retrieve(key);
      expect(stored.concurrency).toEqual(control.Concurrency.shared);
      expect(stored.name).toEqual("");
      expect(stored.handle).toEqual(handle);
    });

    it("should retrieve an existing channel and leave its name on save", async () => {
      const ch = await newVirtualChannel(client);
      const { result } = renderForm(ch.key);
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      expect(result.current.form.value()).toMatchObject({
        name: ch.name,
        dataType: DataType.FLOAT64.toString(),
        virtual: true,
      });
      act(() => result.current.form.set(path.name, id.create()));
      await act(async () => expect(await result.current.saveAsync()).toBe(true));
      expect(result.current.variant).toEqual("success");
      // The caller renames the channel apart, through a plan of what it changes.
      const { name, handle } = ch;
      expect(await client.channels.retrieve(ch.key)).toMatchObject({ name, handle });
    });

    it("should update form when channel is updated externally", async () => {
      const ch = await newVirtualChannel(client);
      const { result } = renderHook(
        () => ({
          form: Channel.useForm({ query: { key: ch.key } }),
          rename: Channel.useRename(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.form.variant).toEqual("success"));
      expect(result.current.form.form.value().name).toEqual(ch.name);
      const name = id.create();
      await act(async () => {
        await result.current.rename.updateAsync({ key: ch.key, name });
      });
      await waitFor(() => expect(result.current.form.form.value().name).toEqual(name));
    });

    it("should handle form with default values", () => {
      const { result } = renderForm();
      expect(result.current.form.value()).toMatchObject({
        name: "",
        dataType: DataType.FLOAT32.toString(),
        virtual: false,
      });
    });

    it("should validate that name cannot be empty", () => {
      const { result } = renderForm();
      act(() => {
        result.current.form.set(path.name, "");
        result.current.form.set(path.virtual, true);
      });
      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(path.name).status.message).toContain(
        "Name is required",
      );
    });

    it("should accept valid names with letters, digits, and underscores", () => {
      const { result } = renderForm();
      act(() => {
        result.current.form.set(path.name, "sensor_temp_123");
        result.current.form.set(path.dataType, DataType.FLOAT32.toString());
      });
      expect(result.current.form.validate()).toBe(true);
      expect(result.current.form.get(path.name).status.variant).not.toBe("error");
    });
  });

  describe("use", () => {
    it("should retrieve a channel by key and follow a rename", async () => {
      const ch = await newVirtualChannel(client);
      const { result } = await renderHookSuspended(
        () => ({ retrieve: Channel.use({ key: ch.key }), rename: Channel.useRename() }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).not.toBeNull());
      expect(result.current.retrieve?.key).toEqual(ch.key);
      expect(result.current.retrieve?.name).toEqual(ch.name);
      const name = id.create();
      await act(async () => {
        await result.current.rename.updateAsync({ key: ch.key, name });
      });
      await waitFor(() => expect(result.current.retrieve?.name).toEqual(name));
    });

    it("should not fetch for plain channels", async () => {
      const plain = await Promise.all([0, 1, 2].map(() => newVirtualChannel(client)));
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

    /** Edits the channel. Returns the variant of the edit and the stored channel. */
    const edit = async (
      { key }: channel.Channel,
      edits: Omit<Channel.EditParams, "key">,
    ) => {
      const { result } = renderHook(() => Channel.useEdit(), { wrapper });
      await act(async () => {
        await result.current.updateAsync({ key, ...edits });
      });
      return {
        variant: result.current.variant,
        stored: await client.channels.retrieve(key),
      };
    };

    it.each([
      ["text without its outer white space", " Inlet \n", "Inlet"],
      ["no text when only white space is left", "  \n ", ""],
      ["text at the cap with white space after it", `${AT_CAP}\n`, AT_CAP],
      ["1,024 multi-byte characters", EMOJI.repeat(1024), EMOJI.repeat(1024)],
    ])("should store %s", async (_, description, expected) => {
      const { variant, stored } = await edit(await createVirtual(), { description });
      expect(variant).toEqual("success");
      expect(stored.description).toEqual(expected);
    });

    it("should refuse a description past the cap and keep the stored one", async () => {
      const { variant, stored } = await edit(await createVirtual(), {
        description: "a".repeat(1025),
      });
      expect(variant).toEqual("error");
      expect(stored.description).toEqual("Old text");
    });

    it("should set a unit and correct it", async () => {
      const ch = await createVirtual();
      const set = await edit(ch, { unit: "psi" });
      expect(set.variant).toEqual("success");
      expect(set.stored.unit).toEqual("psi");
      const { stored } = await edit(ch, {
        unitLabels: [{ key: set.stored.unitKey, unit: "bar" }],
      });
      expect(stored.unit).toEqual("bar");
      expect(stored.name).toEqual(ch.name);
    });

    it("should change the data type and leave the texts", async () => {
      const ch = await createVirtual();
      const { variant, stored } = await edit(ch, {
        dataType: DataType.STRING.toString(),
      });
      expect(variant).toEqual("success");
      expect(stored.dataType.equals(DataType.STRING)).toBe(true);
      expect(stored.name).toEqual(ch.name);
      expect(stored.description).toEqual("Old text");
    });

    it("should change nothing when the Core refuses the data type", async () => {
      const before = await newCalculatedChannel(client, "return 1");
      const { variant, stored } = await edit(before, {
        unit: "psi",
        dataType: DataType.FLOAT32.toString(),
      });
      expect(variant).toEqual("error");
      expect(stored.dataType.equals(before.dataType)).toBe(true);
      expect(stored.unit).toEqual(before.unit);
    });
  });

  describe("unit", () => {
    const createIn = (dataType: DataType, unit: string) =>
      client.channels.create({ name: id.create(), dataType, virtual: true, unit });

    const unitOf = async (key: number) => {
      const { result } = renderHook(() => Channel.useResultUnit({ key }), { wrapper });
      await waitFor(() => expect(result.current.variant).toBe("success"));
      return result.current.data;
    };

    it("should follow a change of the unit", async () => {
      const { key } = await createIn(DataType.FLOAT32, "");
      const { result } = renderHook(() => Channel.useResultUnit({ key }), { wrapper });
      await waitFor(() => expect(result.current.data).toBe(""));
      await act(async () => {
        await client.channels.dispatch(key, channel.setUnit({ unit: "psi" }));
      });
      await waitFor(() => expect(result.current.data).toBe("psi"));
      expect(Channel.cachedUnit(client, key)).toBe("psi");
    });

    it("should be empty for a channel that holds no numbers", async () => {
      const { key } = await createIn(DataType.STRING, "psi");
      expect(await unitOf(key)).toBe("");
      expect(Channel.cachedUnit(client, key)).toBe("");
    });

    it("should be undefined for a channel that the client does not hold", async () => {
      const other = createTestClient();
      const { key } = await createIn(DataType.FLOAT32, "psi");
      expect(Channel.cachedUnit(other, key)).toBeUndefined();
      expect(Channel.cachedUnit(other, 0)).toBe("");
    });
  });

  describe("useResultKind", () => {
    it("should read the icon and flags of a channel and keep them across a rename", async () => {
      const ch = await newVirtualChannel(client);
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
      const source = await newVirtualChannel(client);
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.handle} * 2`,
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

  describe("retrieveList", () => {
    it("should make the first answer of useResultList current", async () => {
      const prefix = `rl${id.create()}`;
      const query = { where: { handle: { startsWith: prefix } } };
      const viewer = createTestClient();
      const create = async (suffix: string): Promise<channel.Key> => {
        const { key } = await client.channels.create({
          handle: `${prefix}_${suffix}`,
          dataType: DataType.FLOAT32,
          virtual: true,
        });
        return key;
      };
      const keysOf = (channels: channel.Channel[] = []): channel.Key[] =>
        channels.map(({ key }) => key).sort((a, b) => a - b);
      const first = await create("a");
      expect(keysOf(await Channel.retrieveList(viewer, query))).toEqual([first]);
      // No reader watches the list of the viewer, so it misses this channel.
      const second = await create("b");
      await Channel.retrieveList(viewer, query);
      const { result } = renderHook(() => Channel.useResultList(query), {
        wrapper: await createAsyncSynnaxWrapper({ client: viewer }),
      });
      expect(keysOf(result.current.data)).toEqual([first, second]);
    });
  });

  describe("useMultiple", () => {
    it("should fetch the full answer when only part of it is cached", async () => {
      const ch1 = await newVirtualChannel(client);
      // A second client creates ch2 so this client's record store holds only ch1: a
      // cached partial answer must not suppress the fetch of the full one.
      const ch2 = await newVirtualChannel(createTestClient());
      const keys = [ch1.key, ch2.key];
      const { result } = await renderHookSuspended(
        () => Channel.useMultiple({ where: { key: { in: keys } } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current).toHaveLength(2));
      expect(result.current?.map((c) => c.key).sort()).toEqual([...keys].sort());
    });

    it("should update when a channel in the list is renamed", async () => {
      const ch1 = await newVirtualChannel(client);
      const ch2 = await newVirtualChannel(client);
      const { result } = await renderHookSuspended(
        () => ({
          retrieve: Channel.useMultiple({
            where: { key: { in: [ch1.key, ch2.key] } },
          }),
          rename: Channel.useRename(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.retrieve).toHaveLength(2));
      const nameOf = (key: channel.Key) =>
        result.current.retrieve?.find((c) => c.key === key)?.name;
      const name = id.create();
      await act(async () => {
        await result.current.rename.updateAsync({ key: ch1.key, name });
      });
      await waitFor(() => expect(nameOf(ch1.key)).toEqual(name));
      expect(nameOf(ch2.key)).toEqual(ch2.name);
    });
  });

  describe("useCalculatedForm", () => {
    const cpath = Channel.calculatedFormPath;

    const storedOf = async (key: calculation.Key) =>
      await createTestClient().calculations.retrieve({ key });

    interface NewValues {
      name?: string;
      expression: string;
      description?: string;
    }

    /** Opens the form of a new calculated channel, and types the values into it. */
    const openNew = (
      { name = id.create(), expression, description }: NewValues,
      formWrapper = wrapper,
    ) => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper: formWrapper,
      });
      act(() => {
        result.current.form.set(cpath.name, name);
        result.current.form.set(cpath.expression, expression);
        if (description != null)
          result.current.form.set(cpath.description, description);
      });
      return result;
    };

    /**
     * Creates a calculation that returns a new source channel. Opens the form of its
     * output.
     */
    const openCalculation = async (operations?: calculation.Operation[]) => {
      const source = await newVirtualChannel(client);
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${source.handle}`,
        operations,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      return { source, calc, result };
    };

    type Result = Awaited<ReturnType<typeof openCalculation>>["result"];

    /** Saves the form, and returns whether the save succeeded. */
    const save = async (result: Result): Promise<boolean> =>
      await act(async () => await result.current.saveAsync());

    const typesOf = (result: Result) =>
      result.current.form.value().operations.map(({ type }) => type);

    it("should follow the unit of a channel that the person takes out", async () => {
      const setUnit = async (key: channel.Key, unit: string) =>
        await client.channels.dispatch(key, [channel.setUnit({ unit })]);
      const { source, calc, result } = await openCalculation();
      await setUnit(source.key, "psi");
      await setUnit(source.key, "bar");
      await waitFor(() => expect(result.current.form.value().units).toHaveLength(1));
      act(() => result.current.form.set(cpath.units, []));
      expect((await storedOf(calc.key)).units).toHaveLength(1);
      expect(await save(result)).toBe(true);
      const stored = await storedOf(calc.key);
      expect(stored.units).toEqual([]);
      expect(stored.expression).toEqual(calc.expression);
    });

    it("should create a calculation and its output channel", async () => {
      const source = await newVirtualChannel(client);
      const name = id.create();
      const expression = `return ${source.handle} * 2`;
      const result = openNew({
        name,
        expression,
        description: "  Twice the source \n",
      });
      expect(await save(result)).toBe(true);
      const { key, calculation: calcKey } = result.current.form.value();
      if (calcKey == null) throw new Error("the form holds no calculation key");
      const stored = await storedOf(calcKey);
      expect(stored.output).toEqual(key);
      expect(stored.expression).toEqual(expression);
      const output = await createTestClient().channels.retrieve(key);
      expect(output.name).toEqual(name);
      expect(output.description).toEqual("Twice the source");
      expect(output.calculated).toBe(true);
    });

    it("should create the output channel in the group of the form", async () => {
      const source = await newVirtualChannel(client);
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
        result.current.form.set(cpath.expression, `return ${source.handle}`);
      });
      expect(await save(result)).toBe(true);
      const output = await client.channels.retrieve(result.current.form.value().key);
      expect(output.group).toEqual(folder.key);
    });

    it("should load and save the expression of a calculation", async () => {
      const { source, calc, result } = await openCalculation();
      const output = await client.channels.retrieve(calc.output);
      expect(result.current.form.value()).toMatchObject({
        name: output.name,
        calculation: calc.key,
        expression: `return ${source.handle}`,
        operations: [{ type: "none", duration: TimeSpan.ZERO }],
      });
      const edited = `return ${source.handle} * 3`;
      act(() => result.current.form.set(cpath.expression, edited));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).expression).toEqual(edited);
    });

    /**
     * Creates a calculation that adds two new source channels, with the first as its
     * primary input. Opens the form of its output.
     */
    const openSum = async () => {
      const first = await newVirtualChannel(client);
      const second = await newVirtualChannel(client);
      const calc = await client.calculations.create({
        name: id.create(),
        expression: `return ${first.handle} + ${second.handle}`,
        primary: first.key,
      });
      const { result } = await renderHookSuspended(
        () => Channel.useCalculatedForm({ query: { key: calc.output } }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.variant).toEqual("success"));
      return { first, second, calc, result };
    };

    const createdKeyOf = (result: Result): calculation.Key => {
      const { calculation: key } = result.current.form.value();
      if (key == null) throw new Error("the form holds no calculation key");
      return key;
    };

    const errorOf = (result: Result) => {
      const { status } = result.current;
      if (status.variant !== "error") throw new Error("expected an error status");
      return { description: status.description, error: status.details.error };
    };

    it("should create a calculation with the primary input of the form", async () => {
      const first = await newVirtualChannel(client);
      const second = await newVirtualChannel(client);
      const result = openNew({
        expression: `return ${first.handle} + ${second.handle}`,
      });
      act(() => result.current.form.set(cpath.primary, second.key));
      expect(await save(result)).toBe(true);
      expect((await storedOf(createdKeyOf(result))).primary).toEqual(second.key);
    });

    it("should load and save the primary input of a calculation", async () => {
      const { first, second, calc, result } = await openSum();
      expect(result.current.form.value().primary).toEqual(first.key);
      expect(result.current.form.value().reads).toEqual([first.key, second.key]);
      act(() => result.current.form.set(cpath.primary, second.key));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).primary).toEqual(second.key);
    });

    it("should remove the primary input when the form clears it", async () => {
      const { first, calc, result } = await openSum();
      expect(result.current.form.value().primary).toEqual(first.key);
      act(() => result.current.form.set(cpath.primary, 0));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).primary).toBeUndefined();
    });

    it("should create with no primary input when the Core refuses a marked one, and keep it in the form", async () => {
      const source = await newVirtualChannel(client);
      const other = await newVirtualChannel(client);
      const result = openNew({ expression: `return ${source.handle}` });
      act(() => {
        result.current.form.set(cpath.primary, other.key);
        result.current.form.set(cpath.primaryUnread, true);
      });
      expect(await save(result)).toBe(true);
      expect((await storedOf(createdKeyOf(result))).primary).toBeUndefined();
      expect(result.current.form.value().primary).toEqual(other.key);
    });

    it("should create with a primary input that the expression reads despite a mark", async () => {
      const source = await newVirtualChannel(client);
      const result = openNew({ expression: `return ${source.name}` });
      act(() => {
        result.current.form.set(cpath.primary, source.key);
        result.current.form.set(cpath.primaryUnread, true);
      });
      expect(await save(result)).toBe(true);
      expect((await storedOf(createdKeyOf(result))).primary).toEqual(source.key);
    });

    it("should keep a stored primary input that the expression reads despite a mark", async () => {
      const { first, calc, result } = await openSum();
      const expression = `return ${first.name} + 1`;
      act(() => {
        result.current.form.set(cpath.expression, expression);
        result.current.form.set(cpath.primaryUnread, true);
      });
      expect(await save(result)).toBe(true);
      expect(await storedOf(calc.key)).toMatchObject({
        expression,
        primary: first.key,
      });
    });

    it("should save a new primary input that the expression reads despite a mark", async () => {
      const { second, calc, result } = await openSum();
      act(() => {
        result.current.form.set(cpath.primary, second.key);
        result.current.form.set(cpath.primaryUnread, true);
      });
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).primary).toEqual(second.key);
    });

    it("should remove the stored primary input when the Core refuses a marked one", async () => {
      const { first, second, calc, result } = await openSum();
      const expression = `return ${first.name} + 1`;
      act(() => {
        result.current.form.set(cpath.expression, expression);
        result.current.form.set(cpath.primary, second.key);
        result.current.form.set(cpath.primaryUnread, true);
      });
      expect(await save(result)).toBe(true);
      const stored = await storedOf(calc.key);
      expect(stored.expression).toEqual(expression);
      expect(stored.primary).toBeUndefined();
    });

    it("should refuse to create a calculation with a primary input it does not read", async () => {
      const source = await newVirtualChannel(client);
      const other = await newVirtualChannel(client);
      const result = openNew({ expression: `return ${source.handle}` });
      act(() => result.current.form.set(cpath.primary, other.key));
      expect(await save(result)).toBe(false);
      const { description, error } = errorOf(result);
      if (!PathError.matchExact(error)) throw error;
      expect(error.path).toEqual(["calculations", "0", "primary"]);
      // The status shows the refusal once.
      expect(description).toEqual(
        `Field "calculations.0.primary": ${error.error.message}`,
      );
    });

    it("should report a refused create with no field path as the refusal", async () => {
      const local = createTestClient();
      const localWrapper = await createAsyncSynnaxWrapper({ client: local });
      // The Core names no field when it denies an input.
      const refusal = new ValidationError("the calculation reads itself");
      vi.spyOn(local.calculations, "create").mockRejectedValueOnce(
        new PathError(["calculations", "0"], refusal),
      );
      const result = openNew({ expression: "return 2" }, localWrapper);
      expect(await save(result)).toBe(false);
      expect(errorOf(result).description).toEqual("The calculation reads itself");
    });

    it("should report the refusal of a save that leaves out a marked primary input", async () => {
      const local = createTestClient();
      const localWrapper = await createAsyncSynnaxWrapper({ client: local });
      const unread = new ValidationError("the expression does not read the channel");
      const refusal = new ValidationError("the calculation reads itself");
      const create = vi
        .spyOn(local.calculations, "create")
        .mockRejectedValueOnce(new PathError(["calculations", "0", "primary"], unread))
        .mockRejectedValueOnce(new PathError(["calculations", "0"], refusal));
      const result = openNew({ expression: "return 2" }, localWrapper);
      act(() => {
        result.current.form.set(cpath.primary, 1);
        result.current.form.set(cpath.primaryUnread, true);
      });
      expect(await save(result)).toBe(false);
      expect(create).toHaveBeenCalledTimes(2);
      expect(errorOf(result).description).toEqual("The calculation reads itself");
    });

    it("should refuse a primary input that the expression does not read", async () => {
      const other = await newVirtualChannel(client);
      const { calc, result } = await openCalculation();
      act(() => result.current.form.set(cpath.primary, other.key));
      expect(await save(result)).toBe(false);
      expect(result.current.variant).toEqual("error");
      expect((await storedOf(calc.key)).primary).toBeUndefined();
    });

    it("should save new operations of a calculated channel and leave its name", async () => {
      const reset = await newVirtualBoolChannel(client);
      const { source, calc, result } = await openCalculation();
      const { name, handle } = await client.channels.retrieve(calc.output);
      const window = { type: "avg", duration: TimeSpan.seconds(5) } as const;
      act(() => {
        // The caller renames the channel apart, through a plan of what it changes.
        result.current.form.set(cpath.name, id.create());
        result.current.form.set(cpath.operations, [{ ...window, reset: reset.key }]);
      });
      expect(await save(result)).toBe(true);
      expect(result.current.variant).toEqual("success");
      const output = await client.channels.retrieve(calc.output);
      expect(output).toMatchObject({ name, handle });
      const stored = await storedOf(calc.key);
      expect(stored.expression).toEqual(`return ${source.handle}`);
      expect(stored.operations).toEqual([{ ...window, reset: reset.key }]);
    });

    it("should save a cleared reset channel as a window with no reset", async () => {
      const reset = await newVirtualBoolChannel(client);
      const window = { type: "avg", duration: TimeSpan.seconds(5) } as const;
      const operations = [{ ...window, reset: reset.key }];
      const { calc, result } = await openCalculation(operations);
      expect(result.current.form.value().operations).toEqual(operations);
      act(() => result.current.form.set(cpath.operations[0].reset, undefined));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).operations).toStrictEqual([window]);
    });

    it("should show no duration as zero and save zero as no duration", async () => {
      const { calc, result } = await openCalculation([
        { type: "avg" },
        { type: "max", duration: TimeSpan.seconds(5) },
      ]);
      const { duration } = result.current.form.value().operations[0];
      expect(TimeSpan.z.parse(duration).isZero).toBe(true);
      act(() => result.current.form.set(cpath.operations[1].duration, TimeSpan.ZERO));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).operations).toEqual([
        { type: "avg" },
        { type: "max" },
      ]);
    });

    it("should save an edit to a loaded operation and keep the ones after it", async () => {
      const max = { type: "max", duration: TimeSpan.seconds(10) } as const;
      const { calc, result } = await openCalculation([
        { type: "avg", duration: TimeSpan.seconds(5) },
        max,
      ]);
      act(() => result.current.form.set(cpath.operations[0].type, "min"));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).operations).toEqual([
        { type: "min", duration: TimeSpan.seconds(5) },
        max,
      ]);
    });

    it("should keep the operations after one that a save took out", async () => {
      const max = { type: "max", duration: TimeSpan.seconds(10) } as const;
      const { source, calc, result } = await openCalculation([
        { type: "avg", duration: TimeSpan.seconds(5) },
        max,
      ]);
      act(() => result.current.form.set(cpath.operations[0].type, "none"));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).operations).toEqual([max]);
      expect(typesOf(result)).toEqual(["none", "max"]);

      act(() =>
        result.current.form.set(cpath.expression, `return ${source.handle} * 2`),
      );
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).operations).toEqual([max]);

      act(() => result.current.form.set(cpath.operations[0].type, "derivative"));
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).operations).toEqual([
        { type: "derivative" },
        max,
      ]);
      expect(typesOf(result)).toEqual(["derivative", "max"]);
    });

    it("should show a remote change to the operations after a save took one out", async () => {
      const { calc, result } = await openCalculation([
        { type: "derivative" },
        { type: "max" },
      ]);
      act(() => result.current.form.set(cpath.operations[0].type, "none"));
      expect(await save(result)).toBe(true);
      await createTestClient().calculations.dispatch(
        calc.key,
        calculation.set({ path: ["operations"], value: [{ type: "min" }] }),
      );
      await waitFor(() => expect(typesOf(result)).toEqual(["min"]));
    });

    it("should save over an expression that another client set during the edit", async () => {
      const { source, calc, result } = await openCalculation();
      const edited = `return ${source.handle} * 3`;
      act(() => result.current.form.set(cpath.expression, edited));
      await createTestClient().calculations.setExpression(
        calc.key,
        `return ${source.handle} * 5`,
      );
      expect(await save(result)).toBe(true);
      expect((await storedOf(calc.key)).expression).toEqual(edited);
    });

    it("should show a remote change to an untouched expression", async () => {
      const { source, calc, result } = await openCalculation();
      const remote = `return ${source.handle} * 9`;
      await createTestClient().calculations.setExpression(calc.key, remote);
      await waitFor(() =>
        expect(result.current.form.value().expression).toEqual(remote),
      );
    });

    it("should save no calculation edit when the Core refuses the expression", async () => {
      const reset = await newVirtualBoolChannel(client);
      const { source, calc, result } = await openCalculation();
      const window = {
        type: "avg",
        duration: TimeSpan.seconds(5),
        reset: reset.key,
      } as const;
      act(() => {
        result.current.form.set(cpath.expression, `return ${id.create()} * 3`);
        result.current.form.set(cpath.operations, [window]);
      });
      const before = await storedOf(calc.key);
      expect(await save(result)).toBe(false);
      const refused = await storedOf(calc.key);
      expect(refused.expression).toEqual(`return ${source.handle}`);
      expect(refused.operations).toEqual(before.operations);
      const edited = `return ${source.handle} * 7`;
      act(() => result.current.form.set(cpath.expression, edited));
      expect(await save(result)).toBe(true);
      const stored = await storedOf(calc.key);
      expect(stored.expression).toEqual(edited);
      expect(stored.operations).toEqual([window]);
    });

    it("should create a channel and its calculation in one request, for a user who cannot update channels", async () => {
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
      const send = spyOnSend(creator);
      const name = id.create();
      const result = openNew(
        { name, expression: "return 2", description: "Two" },
        await createAsyncSynnaxWrapper({ client: creator }),
      );
      const saved = await save(result);
      const [output] = await client.channels.retrieve({
        where: { handle: { eq: name } },
      });
      expect(output.name).toEqual(name);
      expect(output.description).toEqual("Two");
      expect(saved).toBe(true);
      expect(result.current.variant).toEqual("success");
      expect(requestsTo(send, "/calculation/create")).toHaveLength(1);
      expect(requestsTo(send, "/channel/dispatch")).toHaveLength(0);
    });

    describe("an expression that the Core refuses", () => {
      const refuse = async (key: channel.Key | null) => {
        const { result } = await renderHookSuspended(
          () => Channel.useCalculatedForm({ query: key == null ? null : { key } }),
          { wrapper },
        );
        // The field that shows the expression.
        act(() => {
          result.current.form.addFocusHandler(cpath.expression, () => {});
        });
        const missing = id.create();
        act(() => {
          if (key == null) result.current.form.set(cpath.name, id.create());
          result.current.form.set(cpath.expression, `return ${missing} * 3`);
        });
        await act(async () => expect(await result.current.saveAsync()).toBe(false));
        const { status } = result.current.form.get(cpath.expression);
        expect(status.variant).toEqual("error");
        expect(status.message).toMatch(new RegExp(`^Undefined symbol: ${missing}`));
        expect(result.current.variant).toEqual("success");
      };

      it("should show the compile error of a create at its field", async () => {
        await refuse(null);
      });

      it("should show the compile error of an edit at its field", async () => {
        const calc = await client.calculations.create({
          name: id.create(),
          expression: "return 2",
        });
        await refuse(calc.output);
      });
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
      const result = openNew(
        { expression: "return 2" },
        await createAsyncSynnaxWrapper({ client: reader }),
      );
      expect(await save(result)).toBe(false);
      expect(result.current.status.message).toEqual(
        "Failed to create calculated channel",
      );
    });

    it("should leave the name and the description of an existing calculated channel", async () => {
      const { source, calc, result } = await openCalculation();
      const { name, handle, description } = await client.channels.retrieve(calc.output);
      const edited = `return ${source.handle} * 3`;
      act(() => {
        result.current.form.set(cpath.name, "Three times the source");
        result.current.form.set(cpath.description, "Three times the source");
        result.current.form.set(cpath.expression, edited);
      });
      expect(await save(result)).toBe(true);
      const stored = await createTestClient().channels.retrieve(calc.output);
      expect(stored).toMatchObject({ name, handle, description });
      expect((await storedOf(calc.key)).expression).toEqual(edited);
    });

    it.each([
      ["ASCII", "a"],
      ["multi-byte", EMOJI],
    ])("should refuse 1,025 %s characters at the description", (_, character) => {
      const result = openNew({
        expression: "return 1",
        description: character.repeat(1025),
      });
      expect(result.current.form.validate()).toBe(false);
      expect(result.current.form.get(cpath.description).status.message).toEqual(
        "Description must be at most 1024 characters long",
      );
    });

    it.each(["", "sourceChannel * 2"])(
      'should refuse the expression "%s", which returns nothing',
      (expression) => {
        const result = openNew({ expression });
        expect(result.current.form.validate()).toBe(false);
        expect(result.current.form.get(cpath.expression).status.message).toContain(
          "Expression must contain a return statement",
        );
      },
    );

    it("should handle form with default values", () => {
      const { result } = renderHook(() => Channel.useCalculatedForm({ query: null }), {
        wrapper,
      });
      expect(result.current.form.value()).toEqual(Channel.ZERO_CALCULATED_FORM_VALUES);
    });

    it("should update form when calculated channel is updated externally", async () => {
      const ch = await newCalculatedChannel(client, "return 2");
      const { result } = await renderHookSuspended(
        () => ({
          form: Channel.useCalculatedForm({ query: { key: ch.key } }),
          rename: Channel.useRename(),
        }),
        { wrapper },
      );
      await waitFor(() => expect(result.current.form.variant).toEqual("success"));
      expect(result.current.form.form.value().name).toEqual(ch.name);
      const name = id.create();
      await act(async () => {
        await result.current.rename.updateAsync({ key: ch.key, name });
      });
      await waitFor(() => expect(result.current.form.form.value().name).toEqual(name));
    });
  });
});
