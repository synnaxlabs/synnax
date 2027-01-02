// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Synnax, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { userEvent } from "vitest/browser";
import type { z } from "zod";

import { LabJack } from "@/feature/labjack";
import {
  createAnalogWriteChannel,
  createDigitalWriteChannel,
  createLabJackDevice,
} from "@/feature/labjack/testutil";
import { awaitScaleOf, clickNewScale, createScale } from "@/platform/scale/testutil";
import {
  awaitEditableForm,
  clickFailedDeploy,
  createWithHook,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findChannelListItem,
  getAddChannelButton,
  pickChannel,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  reportTaskRunning,
  START_FAILURE,
} from "@/platform/task/testutil";
import { findDialogTriggerByText } from "@/testutil";

const client = createTestClient();

await preloadForms(LabJack.Task.FORMS);

const typeTriggers = (): HTMLElement[] =>
  screen.getAllByRole("button", { name: /^Channel type/ });

const chooseType = async (index: number, type: "Analog" | "Digital") => {
  fireEvent.click(typeTriggers()[index]);
  fireEvent.click(await screen.findByRole("option", { name: type }));
};

// The form renders read-only until the update grant lands, and a preview field renders
// no input, so wait for it to become editable before querying fields.
const renderWrite = async (options: RenderTaskFormTabOptions = {}) => {
  const rendered = await renderTaskFormTab(
    LabJack.Task.FORMS[LabJack.Task.WRITE_TYPE],
    {
      task: ZERO_DRAFT,
      ...options,
    },
  );
  await awaitEditableForm();
  return rendered;
};

const createConfig = (
  device: string,
  channels: LabJack.Task.WriteChannel[],
): z.infer<LabJack.Task.WriteSchemas["config"]> => ({
  ...LabJack.Task.WRITE_SCHEMAS.config.parse({}),
  device,
  channels,
});

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<LabJack.Task.WriteSchemas> = {
  name: "LabJack write task",
  type: LabJack.Task.WRITE_TYPE,
  config: LabJack.Task.WRITE_SCHEMAS.config.parse({}),
};

const createDraft = async (
  client: Synnax,
  config: z.infer<LabJack.Task.WriteSchemas["config"]>,
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, LabJack.Task.WRITE_SCHEMAS, {
    renameIfTaken: true,
  });

/**
 * Deploys config from the form of a new draft. Returns the draft, the deployed task,
 * and the unmount of the form.
 */
const deploy = async (config: z.infer<LabJack.Task.WriteSchemas["config"]>) => {
  const draft = await createDraft(client, config);
  const { container, unmount } = await renderWrite({ client, taskKey: draft.key });
  const task = await deployAndAwaitTask(
    client,
    container,
    draft.key,
    LabJack.Task.WRITE_SCHEMAS,
  );
  return { draft, task, unmount };
};

const savedChannels = async (key: string) =>
  (await client.tasks.retrieve({ key, schemas: LabJack.Task.WRITE_SCHEMAS })).config
    .channels;

const savedPorts = async (key: string) =>
  (await savedChannels(key)).map(({ type, port }) => [type, port]);

describe("Write", () => {
  it("should render output channels with port and type selects", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createDigitalWriteChannel("DIO4"),
        createAnalogWriteChannel("DAC0"),
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    await waitFor(() => expect(screen.getByText("FIO4")).toBeTruthy());
    expect(screen.getByText("DAC0")).toBeTruthy();
    expect(typeTriggers().map((t) => t.textContent)).toEqual(["Digital", "Analog"]);
  });

  it("should swap the channel to the analog port space when Analog is chosen", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    await waitFor(() => expect(screen.getByText("FIO4")).toBeTruthy());
    await chooseType(0, "Analog");
    await waitFor(() => expect(screen.getByText("DAC0")).toBeTruthy());
    expect(screen.queryByText("FIO4")).toBeNull();
  });

  it("should add a zero channel when the list is empty and Add is pressed", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(client, createConfig(dev.key, []));
    await renderWrite({ client, taskKey: draft.key });
    await waitFor(() => expect(screen.getByText("No channels in task")).toBeTruthy());
    fireEvent.click(getAddChannelButton());
    await waitFor(() => expect(screen.getByText("FIO4")).toBeTruthy());
  });

  it("should add the next open port of the same type when Add is pressed", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    await waitFor(() => expect(screen.getByText("FIO4")).toBeTruthy());
    fireEvent.click(getAddChannelButton());
    await waitFor(() => expect(screen.getByText("FIO5")).toBeTruthy());
  });

  it("should copy the selected channel, not the last one, when Add is pressed", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createDigitalWriteChannel("DIO4"),
        createAnalogWriteChannel("DAC0"),
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const fio4 = await findChannelListItem("FIO4");
    fireEvent.click(within(fio4).getByRole("checkbox", { name: "Select" }));
    fireEvent.click(getAddChannelButton());
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["digital", "DIO4"],
        ["analog", "DAC0"],
        ["digital", "DIO5"],
      ]),
    );
  });

  it.each([
    [LabJack.Device.T7_MODEL, { lower: 0, upper: 5 }],
    [LabJack.Device.T8_MODEL, { lower: 0, upper: 10 }],
  ] as const)(
    "should start a new scale of a %s output at the volts of the port",
    async (model, raw) => {
      const dev = await createLabJackDevice(client, { model });
      const draft = await createDraft(
        client,
        createConfig(dev.key, [createAnalogWriteChannel("DAC0")]),
      );
      await renderWrite({ client, taskKey: draft.key });
      fireEvent.click(await screen.findByRole("button", { name: "Scaling: No scale" }));
      await clickNewScale();
      const s = await awaitScaleOf(client, draft.key);
      expect(s.rawUnit).toBe("V");
      expect(s.curve).toMatchObject({ type: "map", raw });
    },
  );

  it("should drop the scale of an output that becomes digital", async () => {
    const s = await createScale(client);
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        { ...createAnalogWriteChannel("DAC0"), type: "analog", scale: s.key },
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    await screen.findByText(s.name);
    await chooseType(0, "Digital");
    await waitFor(() => expect(screen.queryByText(s.name)).toBeNull());
    await waitFor(async () => {
      const [saved] = await savedChannels(draft.key);
      expect(saved.type).toBe("digital");
      expect(saved).not.toHaveProperty("scale");
    });
  });

  it("should name only the scale in the redeploy tooltip", async () => {
    const s = await createScale(client);
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        { ...createAnalogWriteChannel("DAC0"), type: "analog", scale: s.key },
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      `This task or the scale ${s.name} changed since deploy. Redeploy to apply.`,
    );
  });

  it("should update the port from the grid the port button opens", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createDigitalWriteChannel("DIO4"),
        createDigitalWriteChannel("DIO8"),
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    fireEvent.click(await findDialogTriggerByText("FIO4"));
    const dialog = await screen.findByRole("dialog", { name: "Ports" });
    const bank = within(dialog).getByRole("group", { name: "EIO0 to EIO7" });
    const eio0 = within(bank).getByRole("button", { name: "EIO0" });
    expect(eio0.className).toContain("console-port-grid__cell--used");
    fireEvent.click(within(bank).getByRole("button", { name: "EIO2" }));
    await findDialogTriggerByText("EIO2");
    expect(screen.queryByRole("dialog")).toBeNull();
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["digital", "DIO10"],
        ["digital", "DIO8"],
      ]),
    );
  });

  it("should name the port a click in the port picker moves the channel to", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    fireEvent.click(await findDialogTriggerByText("FIO4"));
    const dialog = await screen.findByRole("dialog");
    const bank = within(dialog).getByRole("group", { name: "EIO0 to EIO7" });
    const eio2 = within(bank).getByRole("button", { name: "EIO2" });
    fireEvent.pointerOver(eio2, { pointerType: "mouse" });
    const tooltip = await screen.findByRole("tooltip");
    expect(tooltip.textContent).toBe("Move to EIO2");
    expect(eio2.className).not.toContain("console-port-grid__cell--addable");
  });

  it("should offer no channel actions on a free port of the port picker", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    fireEvent.click(await findDialogTriggerByText("FIO4"));
    const dialog = await screen.findByRole("dialog");
    const bank = within(dialog).getByRole("group", { name: "EIO0 to EIO7" });
    fireEvent.contextMenu(within(bank).getByRole("button", { name: "EIO2" }));
    await waitFor(() => expect(screen.getByText("Reload Console")).toBeTruthy());
    expect(screen.queryByText("Remove")).toBeNull();
  });

  it("should add a channel on the lowest free port of the device", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(client, createConfig(dev.key, []));
    await renderWrite({ client, taskKey: draft.key });
    fireEvent.click(await screen.findByText("Add channel"));
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([["digital", "DIO0"]]),
    );
  });

  it("should move a channel to the lowest free port of its new type", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createDigitalWriteChannel("DIO4"),
        createAnalogWriteChannel("DAC0"),
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    await findDialogTriggerByText("FIO4");
    await chooseType(0, "Analog");
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["analog", "DAC1"],
        ["analog", "DAC0"],
      ]),
    );
  });

  it("should add a channel on a free port, of the type the port takes", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const section = await screen.findByRole("group", { name: "Analog outputs" });
    fireEvent.click(within(section).getByRole("button", { name: "DAC1" }));
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["digital", "DIO4"],
        ["analog", "DAC1"],
      ]),
    );
    expect(screen.getByText("1 of 2 ports used")).toBeTruthy();
  });

  it("should name the port a click on a free port adds a channel on", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const section = await screen.findByRole("group", { name: "Analog outputs" });
    const dac1 = within(section).getByRole("button", { name: "DAC1" });
    expect(dac1.className).toContain("console-port-grid__cell--addable");
    fireEvent.pointerOver(dac1, { pointerType: "mouse" });
    const tooltip = await screen.findByRole("tooltip");
    expect(tooltip.textContent).toBe("Add a channel on DAC1");
  });

  it("should mark a channel's port while the pointer is on its item", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogWriteChannel("DAC1")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const section = await screen.findByRole("group", { name: "Analog outputs" });
    const dac1 = within(section).getByRole("button", { name: "DAC1" });
    fireEvent.pointerEnter(screen.getByRole("option"));
    expect(dac1.className).toContain("console-port-grid__cell--hovered");
    fireEvent.pointerLeave(screen.getByRole("option"));
    expect(dac1.className).not.toContain("console-port-grid__cell--hovered");
  });

  it("should mark a channel's item while the pointer is on its port", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogWriteChannel("DAC1")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const section = await screen.findByRole("group", { name: "Analog outputs" });
    const dac1 = within(section).getByRole("button", { name: "DAC1" });
    fireEvent.pointerEnter(dac1);
    expect(screen.getByRole("option").className).toContain("lyra--hovered");
    fireEvent.pointerLeave(dac1);
    expect(screen.getByRole("option").className).not.toContain("lyra--hovered");
  });

  it("should mark each channel on a port another channel uses", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createAnalogWriteChannel("DAC0"),
        createAnalogWriteChannel("DAC1"),
        createAnalogWriteChannel("DAC0"),
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const trigger = (text: HTMLElement) => text.closest(".lyra-dialog__trigger");
    await waitFor(() => {
      for (const text of screen.getAllByText("DAC0"))
        expect(trigger(text)?.getAttribute("aria-invalid")).toBe("true");
    });
    expect(trigger(screen.getByText("DAC1"))?.getAttribute("aria-invalid")).toBeNull();
    fireEvent.pointerOver(screen.getAllByText("DAC0")[0], { pointerType: "mouse" });
    const tooltip = await screen.findByRole("tooltip");
    expect(tooltip.textContent).toBe("Another channel uses DAC0");
  });

  it("should create command and state channels, and save the task", async () => {
    const dev = await createLabJackDevice(client);
    const { task: created } = await deploy(
      createConfig(dev.key, [
        createDigitalWriteChannel("DIO4"),
        createAnalogWriteChannel("DAC0"),
      ]),
    );
    expect(created.type).toBe(LabJack.Task.WRITE_TYPE);
    expect(created.rack).toBe(dev.rack);
    const [doCh, aoCh] = created.config.channels;
    expect(doCh.cmdChannel).not.toBe(0);
    expect(doCh.stateChannel).not.toBe(0);
    expect(aoCh.cmdChannel).not.toBe(0);
    expect(aoCh.stateChannel).not.toBe(0);

    const { identifier } = dev;
    const doCmd = await client.channels.retrieve(doCh.cmdChannel);
    expect(doCmd.name).toBe(`${identifier}_DIO4_cmd`);
    expect(doCmd.dataType.toString()).toBe("uint8");
    const doState = await client.channels.retrieve(doCh.stateChannel);
    expect(doState.name).toBe(`${identifier}_DIO4_state`);
    const aoCmd = await client.channels.retrieve(aoCh.cmdChannel);
    expect(aoCmd.dataType.toString()).toBe("float32");

    const aoState = await client.channels.retrieve(aoCh.stateChannel);
    expect(aoState.name).toBe(`${identifier}_DAC0_state`);
  });

  it("should honor custom command and state channel names", async () => {
    const dev = await createLabJackDevice(client);
    const cmdName = uniqueName("lj_cmd");
    const stateName = uniqueName("lj_state");
    const { task: created } = await deploy(
      createConfig(dev.key, [
        createDigitalWriteChannel("DIO4", {
          cmdChannelName: cmdName,
          stateChannelName: stateName,
        }),
      ]),
    );
    const [ch] = created.config.channels;
    const cmd = await client.channels.retrieve(ch.cmdChannel);
    expect(cmd.name).toBe(cmdName);
    const state = await client.channels.retrieve(ch.stateChannel);
    expect(state.name).toBe(stateName);
  });

  it("should command and report on the channels that the user picks", async () => {
    const create = async () =>
      await client.channels.create({ name: uniqueName("lj_pick"), dataType: "uint8" });
    const [cmd, state] = [await create(), await create()];
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    const { container } = await renderWrite({ client, taskKey: draft.key });
    const pick = async (label: string, name: string): Promise<void> =>
      await pickChannel(await screen.findByRole("button", { name: label }), name);
    await pick("Command channel", cmd.name);
    // A pick of one never changes the other.
    await waitFor(async () => {
      const [output] = await savedChannels(draft.key);
      expect(output).toMatchObject({ cmdChannel: cmd.key, stateChannel: 0 });
    });
    await pick("State channel", state.name);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.WRITE_SCHEMAS,
    );
    expect(config.channels[0]).toMatchObject({
      cmdChannel: cmd.key,
      stateChannel: state.key,
    });
  });

  it("should offer a state that another task writes, but no such command", async () => {
    // A search for the tag finds both.
    const tag = uniqueName("lj_offer");
    const create = async (suffix: string) =>
      await client.channels.create({ name: `${tag}_${suffix}`, dataType: "uint8" });
    const free = await create("free");
    const held = await create("held");
    const other = await createLabJackDevice(client);
    const writer = await createDraft(
      client,
      createConfig(other.key, [
        createDigitalWriteChannel("DIO4", { stateChannel: held.key }),
      ]),
    );
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const expectOffers = async (label: string, offers: string[]): Promise<void> => {
      fireEvent.click(await screen.findByRole("button", { name: label }));
      const search = await screen.findByPlaceholderText("Search channels...");
      fireEvent.change(search, { target: { value: tag } });
      const list = within(screen.getByRole("dialog"));
      await waitFor(() =>
        expect(list.getAllByRole("option").map((o) => o.textContent)).toEqual([
          ...offers,
          "Create channel",
        ]),
      );
      await userEvent.keyboard("{Escape}");
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    };
    await expectOffers("Command channel", [free.name]);
    await expectOffers("State channel", [free.name, `${held.name}${writer.name}`]);
  });

  it("should show the names deploying gives each channel in the list", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("DIO4")]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const { identifier } = dev;
    expect(await screen.findByText(`${identifier}_DIO4_cmd`)).toBeTruthy();
    expect(screen.getByText(`${identifier}_DIO4_state`)).toBeTruthy();
    expect(screen.queryByText("No channel")).toBeNull();
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      LabJack.Task.useCreateWrite,
      LabJack.Task.WRITE_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });
});

describe("Write disabled channels", () => {
  it("should leave an error on the channels to the list on Start", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalWriteChannel("FIO4", { disabled: true })]),
    );
    const onStatuses = vi.fn();
    const { container } = await renderWrite({ client, taskKey: draft.key, onStatuses });
    await clickFailedDeploy(container);
    expect(screen.getByText("At least one enabled channel is required")).toBeTruthy();
    expect(onStatuses.mock.calls.flat(2)).not.toContainEqual(START_FAILURE);
  });

  it("should show no conflict for a port a disabled channel shares", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createAnalogWriteChannel("DAC0", { disabled: true }),
        createAnalogWriteChannel("DAC0"),
      ]),
    );
    await renderWrite({ client, taskKey: draft.key });
    const section = await screen.findByRole("group", { name: "Analog outputs" });
    const port = within(section).getByRole("button", { name: "DAC0" });
    expect(port.className).toContain("console-port-grid__cell--used");
    expect(port.className).not.toContain("console-port-grid__cell--conflict");
    expect(screen.queryByText("Another channel uses DAC0")).toBeNull();
  });

  it("should deploy and redeploy a disabled channel on a port another channel uses", async () => {
    const dev = await createLabJackDevice(client);
    const first = await deploy(
      createConfig(dev.key, [
        createAnalogWriteChannel("DAC0", { disabled: true }),
        createAnalogWriteChannel("DAC0"),
      ]),
    );
    const { config } = first.task;
    expect(config.channels[0]).toMatchObject({ cmdChannel: 0, stateChannel: 0 });
    expect(config.channels[1].cmdChannel).not.toBe(0);
    expect(config.channels[1].stateChannel).not.toBe(0);
    first.unmount();
    // A task that stays would ask the second one to take its channels.
    await client.tasks.delete(first.task.key);
    await deploy(config);
  });
});
