// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, modbus, type Synnax, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Modbus } from "@/feature/modbus";
import { createModbusServer, saveTaskChannels } from "@/feature/modbus/testutil";
import {
  createScale,
  expectRawChannel,
  pickScale,
  saveRawReading,
} from "@/platform/scale/testutil";
import {
  awaitEditableForm,
  awaitTare,
  clickFailedDeploy,
  commitFieldInput,
  createTaskReadOnlyClient,
  createWithHook,
  deployAndAwaitTask,
  expectRedeployTooltip,
  getAddChannelButton,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  reportTaskRunning,
  reportTaskStopped,
  selectFromDropdown,
  START_FAILURE,
} from "@/platform/task/testutil";
import { findIconButton, getBySelector, getIconButton, resizePage } from "@/testutil";

const client = createTestClient();

await preloadForms(Modbus.Task.FORMS);

// The form renders read-only until the update grant lands, and a preview field renders
// no input, so wait for it to become editable before querying fields.
const renderRead = async (options: RenderTaskFormTabOptions) => {
  const rendered = await renderTaskFormTab(
    Modbus.Task.FORMS[Modbus.Task.READ_TYPE],
    options,
  );
  await awaitEditableForm();
  return rendered;
};

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<Modbus.Task.ReadSchemas> = {
  name: "Modbus read task",
  type: Modbus.Task.READ_TYPE,
  config: Modbus.Task.READ_SCHEMAS.config.parse({}),
};

// The channels of the task, while no menu is open.
const getItems = () => screen.queryAllByRole("option");

// A trigger's label comes from its menu, so the spec finds the trigger by its role.
const findByteOrder = () => screen.findByRole("button", { name: /^Byte order/ });

const createDraft = async (
  client: Synnax,
  config: task.Payload<Modbus.Task.ReadSchemas>["config"],
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, Modbus.Task.READ_SCHEMAS, {
    renameIfTaken: true,
  });

/** @returns the key of a new uint8 channel. */
const createCoil = async (): Promise<channel.Key> =>
  (await client.channels.create({ name: uniqueName("modbus_coil"), dataType: "uint8" }))
    .key;

describe("Read", () => {
  it("should scroll to the channels in a short pane", async () => {
    const draft = await createDraft(client, Modbus.Task.READ_SCHEMAS.config.parse({}));
    await resizePage(1000, 800);
    await renderRead({ client, taskKey: draft.key });
    const form = getBySelector<HTMLElement>(document.body, ".console-task-configure");
    // As the pane of a split does.
    Object.assign(form.style, { flex: "none", height: "300px" });
    // Only the form scrolls for a user. The section around the channels clips.
    getBySelector(form, ":scope > div").scrollTo({ top: 9999, behavior: "instant" });
    const add = getAddChannelButton();
    const { x, y, width, height } = add.getBoundingClientRect();
    // The browser hits the button only where no part of the form clips or covers it.
    const hit = document.elementFromPoint(x + width / 2, y + height / 2);
    expect(add.contains(hit)).toBe(true);
  });

  it("should name the device in the redeploy tooltip", async () => {
    const dev = await createModbusServer(client);
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
    });
    await renderRead({ client, taskKey: draft.key });
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      "This task or its device changed since deploy. Redeploy to apply.",
    );
  });

  it("should save the scale of a register, and offer none for a coil", async () => {
    const s = await createScale(client);
    const dev = await createModbusServer(client);
    const { holding_register: register, coil } = Modbus.Task.READ_CHANNEL_SCHEMAS;
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        register.parse({ type: "holding_register", key: id.create(), address: 0 }),
        coil.parse({ type: "coil", key: id.create(), address: 1 }),
      ],
    });
    await renderRead({ client, taskKey: draft.key });
    // Only the input that reads a number offers a scale.
    const toggle = await screen.findByRole("button", { name: "Scaling: No scale" });
    fireEvent.click(toggle);
    await pickScale(s.name);
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: Modbus.Task.READ_SCHEMAS,
      });
      expect(config.channels[0]).toMatchObject({ scale: s.key });
    });
    expect(toggle.getAttribute("aria-label")).toBe(`Scaling: ${s.name}`);
    expect(screen.getAllByRole("region", { name: /^Scaling of/ })).toHaveLength(1);
    fireEvent.click(toggle);
    expect(screen.queryByRole("region", { name: /^Scaling of/ })).toBeNull();
  });

  it("should create a channel that keeps the fraction of a scaled register", async () => {
    const s = await createScale(client);
    const dev = await createModbusServer(client);
    const register = (address: number, scale?: string) =>
      Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
        type: "holding_register",
        key: id.create(),
        address,
        dataType: "int16",
        scale,
      });
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [register(0, s.key), register(1)],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await waitFor(() => expect(getItems()).toHaveLength(2));
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    const types = await Promise.all(
      config.channels.map(async ({ channel }) =>
        (await client.channels.retrieve(channel)).dataType.toString(),
      ),
    );
    expect(types).toEqual(["float64", "int16"]);
  });

  it("should save the raw readings of a register beside its values", async () => {
    const dev = await createModbusServer(client);
    const name = uniqueName("tank");
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        Modbus.Task.READ_CHANNEL_SCHEMAS.input_register.parse({
          type: "input_register",
          key: id.create(),
          address: 0,
          dataType: "int16",
          name,
        }),
      ],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await screen.findByRole("button", { name: "Scaling: No scale" }));
    await saveRawReading();
    expect(await screen.findByText(`${name}_raw`)).toBeTruthy();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    const [input] = config.channels;
    if (input.type !== "input_register") throw new Error("expected a register");
    await expectRawChannel(client, input);
  });

  it("should save the raw readings of a copy to a channel of its own", async () => {
    const dev = await createModbusServer(client);
    const name = uniqueName("tank");
    const [ch, raw] = await client.channels.create(
      [name, `${name}_raw`].map((n) => ({
        name: n,
        dataType: "float64",
        virtual: true,
      })),
    );
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
          type: "holding_register",
          key: id.create(),
          channel: ch.key,
          raw: { channel: raw.key },
        }),
      ],
    });
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await screen.findByRole("button", { name: "Add channel" }));
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: Modbus.Task.READ_SCHEMAS,
      });
      expect(config.channels).toMatchObject([
        { channel: ch.key, raw: { channel: raw.key } },
        { address: 1, channel: 0, raw: { channel: 0 } },
      ]);
    });
  });

  it("should show the whole scale when it opens from the end of a wide list", async () => {
    const dev = await createModbusServer(client);
    const { holding_register: register } = Modbus.Task.READ_CHANNEL_SCHEMAS;
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        register.parse({ type: "holding_register", key: id.create(), address: 0 }),
      ],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    const box = getBySelector<HTMLElement>(container, ".console-task-configure");
    box.style.width = "600px";
    const list = getBySelector(container, ".console-channel-list");
    const toggle = await screen.findByRole("button", { name: "Scaling: No scale" });
    toggle.scrollIntoView();
    const left = (el: Element): number => el.getBoundingClientRect().left;
    const item = getBySelector(container, ".console-list-channel-item");
    expect(left(item)).toBeLessThan(left(list));
    fireEvent.click(toggle);
    const drawer = await screen.findByRole("region", { name: /^Scaling of/ });
    await waitFor(() => expect(left(drawer)).toBeGreaterThanOrEqual(left(list)));
  });

  it("should tare a float channel from its button while the task runs", async () => {
    const dev = await createModbusServer(client);
    const float = await client.channels.create({
      name: uniqueName("tare"),
      dataType: "float32",
      virtual: true,
    });
    const entry = Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
      type: "holding_register",
      key: id.create(),
      address: 0,
      dataType: "float32",
      channel: float.key,
    });
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [entry],
    });
    await reportTaskRunning(client, draft);
    const args = await awaitTare(client, draft.key, async () => {
      const { container } = await renderRead({ client, taskKey: draft.key });
      fireEvent.click(await findIconButton(container, "tare"));
    });
    expect(args).toEqual({ keys: [float.key] });
  });

  it("should build channels in the form and create them on the Core on deploy", async () => {
    const dev = await createModbusServer(client);
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
    });
    const { container } = await renderRead({
      client,
      taskKey: draft.key,
    });
    await screen.findByText(dev.name);

    fireEvent.click(getIconButton(container, "add"));
    await waitFor(() => expect(getItems()).toHaveLength(1));
    fireEvent.click(getIconButton(container, "add"));
    await waitFor(() => expect(getItems()).toHaveLength(2));

    fireEvent.click(
      within(getItems()[1]).getByRole("button", { name: /^Register type/ }),
    );
    fireEvent.click(await screen.findByText("Input register"));
    await waitFor(() => within(getItems()[1]).getByText("Input register"));

    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    expect(created.rack).toBe(dev.rack);
    const config = created.config;
    expect(config.device).toBe(dev.key);
    expect(config.channels).toHaveLength(2);
    const [coil, register] = config.channels;
    expect(coil.type).toBe("coil");
    expect(coil.address).toBe(0);
    expect(coil.channel).not.toBe(0);
    expect(register.type).toBe("input_register");
    expect(register.address).toBe(1);
    expect(register.channel).not.toBe(0);

    const coilCh = await client.channels.retrieve(coil.channel);
    expect(coilCh.name).toBe(`${dev.name}_coil_input_0`);
    const updated = await client.modbus.servers.retrieve({ key: dev.key });
    expect(updated.reads).toContainEqual({
      key: expect.any(String),
      location: { table: "coil", address: 0 },
      channel: coil.channel,
    });
    const registerCh = await client.channels.retrieve(register.channel);
    expect(registerCh.name.startsWith(`${dev.name}_register_input_1`)).toBe(true);
    expect(registerCh.dataType.toString()).toBe("uint16");
  });

  it("should bind a new entry to the channel the server already binds", async () => {
    const dev = await createModbusServer(client);
    const config = { ...Modbus.Task.READ_SCHEMAS.config.parse({}), device: dev.key };
    const firstDraft = await createDraft(client, config);
    const first = await renderRead({ client, taskKey: firstDraft.key });
    await screen.findByText(dev.name);
    fireEvent.click(getIconButton(first.container, "add"));
    await waitFor(() => expect(getItems()).toHaveLength(1));
    const firstTask = await deployAndAwaitTask(
      client,
      first.container,
      firstDraft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    first.unmount();
    const existing = await client.channels.retrieve(
      firstTask.config.channels[0].channel,
    );
    const secondDraft = await createDraft(client, config);
    const second = await renderRead({ client, taskKey: secondDraft.key });
    await screen.findByText(dev.name);
    fireEvent.click(getIconButton(second.container, "add"));
    await screen.findByText(existing.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: secondDraft.key,
        schemas: Modbus.Task.READ_SCHEMAS,
      });
      expect(saved.config.channels[0].channel).toBe(existing.key);
    });
  });

  it("should reuse the existing channels when redeploying", async () => {
    const dev = await createModbusServer(client);
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
    });
    const first = await renderRead({
      client,
      taskKey: draft.key,
    });
    await screen.findByText(dev.name);
    fireEvent.click(getIconButton(first.container, "add"));
    await waitFor(() => expect(getItems()).toHaveLength(1));
    const deployed = await deployAndAwaitTask(
      client,
      first.container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    const afterFirst = await client.modbus.servers.retrieve({ key: dev.key });
    await reportTaskStopped(client, deployed.payload);
    first.unmount();

    const second = await renderRead({
      client,
      taskKey: draft.key,
    });
    await waitFor(() => expect(getItems()).toHaveLength(1));
    await deployAndAwaitTask(
      client,
      second.container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    const afterSecond = await client.modbus.servers.retrieve({ key: dev.key });
    expect(afterSecond.reads).toEqual(afterFirst.reads);
    const matches = await client.channels.retrieve([`${dev.name}_coil_input_0`]);
    expect(matches).toHaveLength(1);
  });

  it("should keep the channel of an enabled read that a disabled read repeats", async () => {
    const dev = await createModbusServer(client);
    const name = uniqueName("modbus_enabled");
    const holding = (overrides: { name: string; disabled: boolean }) =>
      Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
        type: "holding_register",
        key: id.create(),
        address: 0,
        ...overrides,
      });
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        holding({ name, disabled: false }),
        holding({ name: uniqueName("modbus_disabled"), disabled: true }),
      ],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await waitFor(() => expect(getItems()).toHaveLength(2));
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    const enabled = await client.channels.retrieve(deployed.config.channels[0].channel);
    expect(enabled.name).toBe(name);
    await screen.findByText(name);
    const saved = await client.tasks.retrieve({
      key: draft.key,
      schemas: Modbus.Task.READ_SCHEMAS,
    });
    expect(saved.config.channels[1].channel).toBe(0);
  });

  describe("two reads of one register, with one enabled", () => {
    const setup = async (scale?: string) => {
      const dev = await createModbusServer(client);
      const holding = (name: string, disabled: boolean) =>
        Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
          type: "holding_register",
          key: id.create(),
          address: 0,
          name,
          disabled,
        });
      const first = holding(uniqueName("modbus_first"), false);
      const second = { ...holding(uniqueName("modbus_second"), true), scale };
      const draft = await createDraft(client, {
        ...Modbus.Task.READ_SCHEMAS.config.parse({}),
        device: dev.key,
        channels: [first, second],
      });
      const deploy = async (firstDisabled: boolean) => {
        const saved = await client.tasks.retrieve({
          key: draft.key,
          schemas: Modbus.Task.READ_SCHEMAS,
        });
        await saveTaskChannels(
          client,
          draft.key,
          saved.config.channels.map((c) => ({
            ...c,
            disabled: c.key === first.key ? firstDisabled : !firstDisabled,
          })),
        );
        const { container, unmount } = await renderRead({ client, taskKey: draft.key });
        await waitFor(() => expect(getItems()).toHaveLength(2));
        const deployed = await deployAndAwaitTask(
          client,
          container,
          draft.key,
          Modbus.Task.READ_SCHEMAS,
        );
        await reportTaskStopped(client, deployed.payload);
        unmount();
        return deployed.config.channels.map((c) => c.channel);
      };
      return { first, second, deploy };
    };

    it("should keep the channel of each read when the enabled read swaps", async () => {
      const { first, second, deploy } = await setup();
      const [firstKey] = await deploy(false);
      const [, secondKey] = await deploy(true);
      const [firstCh, secondCh] = await Promise.all(
        [firstKey, secondKey].map(async (k) => await client.channels.retrieve(k)),
      );
      expect(firstCh.name).toBe(first.name);
      expect(secondCh.name).toBe(second.name);
      expect(await deploy(false)).toEqual([firstKey, secondKey]);
    });

    it("should keep the channel of a scaled read after an edit to its type", async () => {
      const s = await createScale(client);
      const { deploy } = await setup(s.key);
      await deploy(false);
      const [, key] = await deploy(true);
      await client.channels.dispatch(key, [
        channel.set({ path: ["data_type"], value: "float32" }),
      ]);
      await deploy(false);
      const [, kept] = await deploy(true);
      expect(kept).toBe(key);
    });
  });

  describe("generated names held by a disabled read", () => {
    const holding = (disabled: boolean) =>
      Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
        type: "holding_register",
        key: id.create(),
        address: 0,
        disabled,
      });

    const setup = async () => {
      const dev = await createModbusServer(client);
      const first = holding(false);
      const second = holding(true);
      const draft = await createDraft(client, {
        ...Modbus.Task.READ_SCHEMAS.config.parse({}),
        device: dev.key,
        channels: [first, second],
      });
      const save = async (
        update: (c: Modbus.Task.ReadChannel) => { disabled: boolean; channel?: number },
      ) => {
        const saved = await client.tasks.retrieve({
          key: draft.key,
          schemas: Modbus.Task.READ_SCHEMAS,
        });
        await saveTaskChannels(
          client,
          draft.key,
          saved.config.channels.map((c) => ({ ...c, ...update(c) })),
        );
      };
      const deploy = async () => {
        const { container, unmount } = await renderRead({
          client,
          taskKey: draft.key,
        });
        await waitFor(() => expect(getItems()).toHaveLength(2));
        const deployed = await deployAndAwaitTask(
          client,
          container,
          draft.key,
          Modbus.Task.READ_SCHEMAS,
        );
        await reportTaskStopped(client, deployed.payload);
        unmount();
        return deployed.config.channels.map((c) => c.channel);
      };
      return { first, draft, save, deploy };
    };

    it("should show the numbered name before deploying", async () => {
      const { first, draft, save, deploy } = await setup();
      const [firstKey] = await deploy();
      await save((c) => ({ disabled: c.key === first.key }));
      const { name } = await client.channels.retrieve(firstKey);
      await renderRead({ client, taskKey: draft.key });
      await screen.findByText(`${name}_2`);
    });

    it("should number the name of a read that takes the place of a disabled read", async () => {
      const { first, save, deploy } = await setup();
      const [firstKey] = await deploy();
      await save((c) => ({ disabled: c.key === first.key }));
      const [, secondKey] = await deploy();
      expect(secondKey).not.toBe(firstKey);
      const [firstCh, secondCh] = await Promise.all(
        [firstKey, secondKey].map(async (k) => await client.channels.retrieve(k)),
      );
      expect(secondCh.name).toBe(`${firstCh.name}_2`);
      await save((c) => ({ disabled: c.key !== first.key }));
      expect(await deploy()).toEqual([firstKey, secondKey]);
    });

    it("should not bind a read to a channel that a disabled read also holds", async () => {
      const { first, save, deploy } = await setup();
      const [firstKey] = await deploy();
      await save((c) => ({ disabled: c.key === first.key, channel: firstKey }));
      const [kept, secondKey] = await deploy();
      expect(kept).toBe(firstKey);
      expect(secondKey).not.toBe(firstKey);
    });
  });

  it("should keep the channel of its own read when another read binds first", async () => {
    const dev = await createModbusServer(client);
    const other = await createCoil();
    const own = await createCoil();
    const coil = (address: number) =>
      Modbus.Task.READ_CHANNEL_SCHEMAS.coil.parse({ type: "coil", address });
    await Modbus.Task.bind(client, dev, {
      reads: [
        { location: Modbus.Task.readLocation(coil(5)), channel: other },
        { location: Modbus.Task.readLocation(coil(0)), channel: own },
      ],
    });
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [{ ...coil(0), channel: own }],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await waitFor(() => expect(getItems()).toHaveLength(1));
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    expect(deployed.config.channels[0].channel).toBe(own);
    const stored = await client.modbus.servers.retrieve({ key: dev.key });
    expect(Modbus.Task.readChannels(stored, coil(0))).toEqual([own]);
  });

  it("should keep a virtual channel that the server binds to its value", async () => {
    const dev = await createModbusServer(client);
    const virtual = await client.channels.create({
      name: uniqueName("modbus_virtual"),
      dataType: "uint8",
      virtual: true,
    });
    const coil = Modbus.Task.READ_CHANNEL_SCHEMAS.coil.parse({
      type: "coil",
      address: 0,
    });
    await Modbus.Task.bind(client, dev, {
      reads: [{ location: Modbus.Task.readLocation(coil), channel: virtual.key }],
    });
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [{ ...coil, channel: virtual.key }],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await waitFor(() => expect(getItems()).toHaveLength(1));
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    expect(deployed.config.channels[0].channel).toBe(virtual.key);
    const stored = await client.modbus.servers.retrieve({ key: dev.key });
    expect(Modbus.Task.readChannels(stored, coil)).toEqual([virtual.key]);
  });

  it("should keep the channel of an entry when the server binds another one to its value first", async () => {
    const dev = await createModbusServer(client);
    const other = await createCoil();
    const own = await createCoil();
    const coil = Modbus.Task.READ_CHANNEL_SCHEMAS.coil.parse({
      type: "coil",
      address: 0,
    });
    const location = Modbus.Task.readLocation(coil);
    await Modbus.Task.bind(client, dev, {
      reads: [{ location, channel: other }],
    });
    await Modbus.Task.bind(
      client,
      await client.modbus.servers.retrieve({ key: dev.key }),
      {
        reads: [{ location, channel: own }],
      },
    );
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [{ ...coil, channel: own }],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await waitFor(() => expect(getItems()).toHaveLength(1));
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    expect(deployed.config.channels[0].channel).toBe(own);
    const stored = await client.modbus.servers.retrieve({ key: dev.key });
    expect(Modbus.Task.readChannels(stored, coil)).toEqual([other, own]);
  });

  it("should deploy a string register to a string channel", async () => {
    const dev = await createModbusServer(client);
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        Modbus.Task.READ_CHANNEL_SCHEMAS.input_register.parse({
          type: "input_register",
          key: id.create(),
          address: 305,
        }),
      ],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await selectFromDropdown("Input register", "Input register string");
    commitFieldInput(
      await screen.findByLabelText<HTMLInputElement>("String length"),
      "6",
    );
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    const [str] = created.config.channels;
    expect(str).toMatchObject({ type: "input_register_string", length: 6 });
    const ch = await client.channels.retrieve(str.channel);
    expect(ch.name).toBe(`${dev.name}_register_input_305_str`);
    expect(ch.dataType.toString()).toBe("string");
  });

  it("should not reuse a channel that has the typed name", async () => {
    const dev = await createModbusServer(client);
    const name = uniqueName("modbus_taken");
    await client.channels.create({ name, dataType: "uint8" });
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        {
          ...Modbus.Task.READ_CHANNEL_SCHEMAS.coil.parse({ type: "coil" }),
          key: id.create(),
          name,
        },
      ],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await clickFailedDeploy(container);
    expect((await client.modbus.servers.retrieve({ key: dev.key })).reads).toEqual([]);
  });

  it("should deploy a register bit to a uint8 channel named by its bit", async () => {
    const dev = await createModbusServer(client);
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        Modbus.Task.READ_CHANNEL_SCHEMAS.input_register_bit.parse({
          type: "input_register_bit",
          key: id.create(),
          address: 141,
        }),
      ],
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    commitFieldInput(await screen.findByLabelText<HTMLInputElement>("Bit"), "5");
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      Modbus.Task.READ_SCHEMAS,
    );
    const [bit] = created.config.channels;
    expect(bit).toMatchObject({ address: 141, bit: 5 });
    const ch = await client.channels.retrieve(bit.channel);
    expect(ch.name).toBe(`${dev.name}_register_bit_input_141_5`);
    expect(ch.dataType.toString()).toBe("uint8");
  });

  it("should store a six-digit Modicon address of the channel's table", async () => {
    const dev = await createModbusServer(client);
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        Modbus.Task.READ_CHANNEL_SCHEMAS.input_register.parse({
          type: "input_register",
          key: id.create(),
        }),
      ],
    });
    await renderRead({ client, taskKey: draft.key });
    const address = await screen.findByLabelText<HTMLInputElement>("Address");
    commitFieldInput(address, "300004");
    await waitFor(() => expect(address.value).toBe("3"));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: Modbus.Task.READ_SCHEMAS,
      });
      expect(saved.config.channels[0].address).toBe(3);
    });
  });

  it("should mark an address of another table until a valid entry", async () => {
    const dev = await createModbusServer(client);
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [
        Modbus.Task.READ_CHANNEL_SCHEMAS.input_register.parse({
          type: "input_register",
          key: id.create(),
        }),
      ],
    });
    await renderRead({ client, taskKey: draft.key });
    const address = await screen.findByLabelText<HTMLInputElement>("Address");
    commitFieldInput(address, "400004");
    await waitFor(() => expect(address.getAttribute("aria-invalid")).toBe("true"));
    expect(screen.getByText("300001")).toBeTruthy();
    commitFieldInput(address, "300004");
    await screen.findByText("300004");
    expect(address.getAttribute("aria-invalid")).toBeNull();
  });

  it("should leave an address that two channels read to its field on Start", async () => {
    const dev = await createModbusServer(client);
    const holding = () =>
      Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
        type: "holding_register",
        key: id.create(),
        address: 10,
        dataType: "uint16",
      });
    const draft = await createDraft(client, {
      ...Modbus.Task.READ_SCHEMAS.config.parse({}),
      device: dev.key,
      channels: [holding(), holding()],
    });
    const onStatuses = vi.fn();
    const { container } = await renderRead({ client, taskKey: draft.key, onStatuses });
    await clickFailedDeploy(container);
    const addresses = screen.getAllByLabelText("Address");
    expect(addresses[1].getAttribute("aria-invalid")).toBe("true");
    expect(onStatuses.mock.calls.flat(2)).not.toContainEqual(START_FAILURE);
  });

  describe("byte and word order", () => {
    const createRegisterDraft = async (dataType: string, swapWords: boolean) => {
      const dev = await createModbusServer(client, {
        connection: { bytesSwapped: false, wordsSwapped: swapWords },
      });
      const register = Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
        type: "holding_register",
        key: id.create(),
        dataType,
      });
      const draft = await createDraft(client, {
        ...Modbus.Task.READ_SCHEMAS.config.parse({}),
        device: dev.key,
        channels: [register],
      });
      return { dev, draft };
    };

    const deployRegister = async (container: HTMLElement, key: task.Key) => {
      const created = await deployAndAwaitTask(
        client,
        container,
        key,
        Modbus.Task.READ_SCHEMAS,
      );
      const [register] = created.config.channels;
      if (register.type !== "holding_register")
        throw new Error(`expected a holding register, got ${register.type}`);
      return register;
    };

    it("should show the device's order and leave the channel unset on deploy", async () => {
      const { draft } = await createRegisterDraft("float32", true);
      const { container } = await renderRead({ client, taskKey: draft.key });
      const trigger = await findByteOrder();
      within(trigger).getByText("From device");
      within(trigger).getByText("Big-endian");
      const register = await deployRegister(container, draft.key);
      expect(register.bytesSwapped).toBeUndefined();
      expect(register.wordsSwapped).toBeUndefined();
    });

    it("should name a device without swaps a word swap, as the Driver reads the low word first", async () => {
      const { draft } = await createRegisterDraft("float32", false);
      await renderRead({ client, taskKey: draft.key });
      const trigger = await findByteOrder();
      within(trigger).getByText("Word swap");
      fireEvent.click(trigger);
      await screen.findByText("CDAB");
    });

    it("should store the override picked on a register channel", async () => {
      const { draft } = await createRegisterDraft("float32", true);
      const { container } = await renderRead({ client, taskKey: draft.key });
      fireEvent.click(await findByteOrder());
      fireEvent.click(await screen.findByText("Byte swap"));
      const register = await deployRegister(container, draft.key);
      expect(register.bytesSwapped).toBe(true);
      expect(register.wordsSwapped).toBe(true);
    });

    it("should not open the order options without permission to update the task", async () => {
      const { draft } = await createRegisterDraft("float32", true);
      await renderTaskFormTab(Modbus.Task.FORMS[Modbus.Task.READ_TYPE], {
        client,
        taskKey: draft.key,
        as: await createTaskReadOnlyClient(client, [modbus.server.TYPE_RESOURCE_ID]),
      });
      fireEvent.click(await findByteOrder());
      expect(screen.queryByText("Byte swap")).toBeNull();
    });

    it("should offer only the two byte orders for a type that fits in one register", async () => {
      const { draft } = await createRegisterDraft("uint16", true);
      await renderRead({ client, taskKey: draft.key });
      fireEvent.click(await findByteOrder());
      await screen.findByText("Little-endian");
      expect(screen.queryByText("Byte swap")).toBeNull();
      expect(screen.queryByText("Word swap")).toBeNull();
    });
  });

  describe("channels", () => {
    const renderChannels = async (channels: Modbus.Task.ReadChannel[]) => {
      const dev = await createModbusServer(client);
      const draft = await createDraft(client, {
        ...Modbus.Task.READ_SCHEMAS.config.parse({}),
        device: dev.key,
        channels,
      });
      const rendered = await renderRead({ client, taskKey: draft.key });
      await waitFor(() => expect(getItems()).toHaveLength(channels.length));
      return rendered;
    };

    const holding = (address: number, dataType: string) =>
      Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
        type: "holding_register",
        key: id.create(),
        address,
        dataType,
      });

    const coil = (address: number) =>
      Modbus.Task.READ_CHANNEL_SCHEMAS.coil.parse({
        type: "coil",
        key: id.create(),
        address,
      });

    it("should show a heading for each column", async () => {
      await renderChannels([coil(0)]);
      for (const name of ["Type", "Address", "Data type", "Byte order", "Channel"])
        expect(screen.getByText(name)).toBeTruthy();
    });

    it("should show the last address of a channel that spans several", async () => {
      await renderChannels([holding(10, "float32")]);
      expect(within(getItems()[0]).getByText("–11")).toBeTruthy();
    });

    it("should mark the addresses of channels that read the same register", async () => {
      await renderChannels([holding(10, "float32"), holding(11, "uint16"), coil(11)]);
      const marked = getItems().map(
        (item) => item.querySelector(".console-modbus__address--overlap") != null,
      );
      expect(marked).toEqual([true, true, false]);
    });

    it("should map each register type in use on its own lane", async () => {
      const { container } = await renderChannels([holding(10, "uint16"), coil(0)]);
      const lanes = [...container.querySelectorAll(".console-modbus__lane-name")].map(
        (lane) => lane.textContent,
      );
      expect(lanes).toEqual(["Coil", "Holding register"]);
    });

    it("should draw one band where many channels read the same addresses", async () => {
      const { container } = await renderChannels([
        holding(10, "float32"),
        holding(10, "float32"),
        holding(10, "float32"),
      ]);
      expect(container.querySelectorAll(".console-modbus__overlap")).toHaveLength(1);
    });

    it("should show the Modicon address after the offset", async () => {
      await renderChannels([holding(10, "float32")]);
      expect(within(getItems()[0]).getByText("400011")).toBeTruthy();
    });

    it("should add and select a channel at the free address the map is clicked at", async () => {
      const { container } = await renderChannels([
        holding(0, "uint16"),
        holding(3, "uint16"),
      ]);
      const track = container.querySelector<HTMLElement>(".console-modbus__track");
      if (track == null) throw new Error("no track");
      vi.spyOn(track, "getBoundingClientRect").mockReturnValue(
        new DOMRect(0, 0, 400, 8),
      );
      fireEvent.pointerMove(track, { clientX: 150 });
      fireEvent.click(track);
      await waitFor(() => expect(getItems()).toHaveLength(3));
      const address = within(getItems()[2]).getByRole<HTMLInputElement>("textbox", {
        name: "Address",
      });
      expect(address.value).toBe("1");
      expect(getItems().map((item) => item.getAttribute("aria-selected"))).toEqual([
        "false",
        "false",
        "true",
      ]);
    });

    it("should not add a channel from the map of a read-only task", async () => {
      const dev = await createModbusServer(client);
      const draft = await createDraft(client, {
        ...Modbus.Task.READ_SCHEMAS.config.parse({}),
        device: dev.key,
        channels: [holding(0, "uint16"), holding(3, "uint16")],
      });
      const { container } = await renderTaskFormTab(
        Modbus.Task.FORMS[Modbus.Task.READ_TYPE],
        {
          client,
          taskKey: draft.key,
          as: await createTaskReadOnlyClient(client, [modbus.server.TYPE_RESOURCE_ID]),
        },
      );
      await waitFor(() => expect(getItems()).toHaveLength(2));
      const track = container.querySelector<HTMLElement>(".console-modbus__track");
      if (track == null) throw new Error("no track");
      vi.spyOn(track, "getBoundingClientRect").mockReturnValue(
        new DOMRect(0, 0, 400, 8),
      );
      fireEvent.pointerMove(track, { clientX: 150 });
      expect(container.querySelector(".console-modbus__free")).toBeNull();
      fireEvent.click(track);
      expect(getItems()).toHaveLength(2);
    });

    it("should not add a channel when a used address is clicked", async () => {
      const { container } = await renderChannels([coil(0), coil(1)]);
      const segment = container.querySelector(".console-modbus__segment");
      if (segment == null) throw new Error("no segment");
      fireEvent.click(segment);
      expect(getItems()).toHaveLength(2);
    });

    it("should select a channel when its segment in the map is clicked", async () => {
      const { container } = await renderChannels([coil(0), coil(1)]);
      fireEvent.click(container.querySelectorAll(".console-modbus__segment")[1]);
      expect(getItems().map((item) => item.getAttribute("aria-selected"))).toEqual([
        "false",
        "true",
      ]);
    });

    it("should mark a channel's item while the pointer is on its segment", async () => {
      const { container } = await renderChannels([coil(0), coil(1)]);
      fireEvent.pointerEnter(container.querySelectorAll(".console-modbus__segment")[1]);
      expect(
        getItems().map((item) => item.classList.contains("lyra--hovered")),
      ).toEqual([false, true]);
    });

    it("should open a channel's menu from its segment in the map", async () => {
      const { container } = await renderChannels([coil(0), coil(1)]);
      fireEvent.contextMenu(container.querySelectorAll(".console-modbus__segment")[1]);
      fireEvent.click(await screen.findByText("Disable"));
      await waitFor(() =>
        expect(
          getItems().map((item) =>
            item.classList.contains("console-list-channel-item--disabled"),
          ),
        ).toEqual([false, true]),
      );
      expect(
        container.querySelectorAll(".console-modbus__segment--disabled"),
      ).toHaveLength(1);
    });

    it("should not select a channel when a field is edited", async () => {
      await renderChannels([coil(0)]);
      fireEvent.click(within(getItems()[0]).getByRole("textbox", { name: "Address" }));
      expect(getItems()[0].getAttribute("aria-selected")).toBe("false");
    });
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      Modbus.Task.useCreateRead,
      Modbus.Task.READ_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });

  describe("add channel", () => {
    it.each([
      { dataType: "uint16", address: 11 },
      { dataType: "float32", address: 12 },
      { dataType: "float64", address: 14 },
    ])(
      "should place a new channel after the last register of a $dataType channel",
      async ({ dataType, address }) => {
        const dev = await createModbusServer(client);
        const register = Modbus.Task.READ_CHANNEL_SCHEMAS.holding_register.parse({
          type: "holding_register",
          key: id.create(),
          address: 10,
          dataType,
        });
        const draft = await createDraft(client, {
          ...Modbus.Task.READ_SCHEMAS.config.parse({}),
          device: dev.key,
          channels: [register],
        });
        const { container } = await renderRead({ client, taskKey: draft.key });
        await screen.findByText(dev.name);
        fireEvent.click(getIconButton(container, "add"));
        await waitFor(async () => {
          const saved = await client.tasks.retrieve({
            key: draft.key,
            schemas: Modbus.Task.READ_SCHEMAS,
          });
          expect(saved.config.channels[1]?.address).toBe(address);
        });
      },
    );

    it.each([
      {
        last: "bit 15 of a register",
        channel: Modbus.Task.READ_CHANNEL_SCHEMAS.input_register_bit.parse({
          type: "input_register_bit",
          address: 10,
          bit: 15,
        }),
        next: { address: 11, bit: 0 },
      },
      {
        last: "a string of seven characters",
        channel: Modbus.Task.READ_CHANNEL_SCHEMAS.input_register_string.parse({
          type: "input_register_string",
          address: 10,
          length: 7,
        }),
        next: { address: 14 },
      },
    ])("should place a new channel after $last", async ({ channel, next }) => {
      const dev = await createModbusServer(client);
      const draft = await createDraft(client, {
        ...Modbus.Task.READ_SCHEMAS.config.parse({}),
        device: dev.key,
        channels: [{ ...channel, key: id.create() }],
      });
      const { container } = await renderRead({ client, taskKey: draft.key });
      await screen.findByText(dev.name);
      fireEvent.click(getIconButton(container, "add"));
      await waitFor(async () => {
        const saved = await client.tasks.retrieve({
          key: draft.key,
          schemas: Modbus.Task.READ_SCHEMAS,
        });
        expect(saved.config.channels[1]).toMatchObject(next);
      });
    });
  });
});
