// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import {
  createHardware,
  createNIDevice,
  renderNITaskForm,
} from "@/feature/ni/task/testutil";
import { awaitScaleOf, clickNewScale, createScale } from "@/platform/scale/testutil";
import {
  awaitChannelSlots,
  clickFailedDeploy,
  commitFieldInput,
  createWithHook,
  deployAndAwaitTask,
  expectNameError,
  expectRedeployTooltip,
  findChannelListItem,
  findSectionSelect,
  pickChannel,
  preloadForms,
  reportTaskRunning,
  selectFromDropdown,
} from "@/platform/task/testutil";
import { isSelectButtonSelected } from "@/testutil";

const client = createTestClient();

await preloadForms(NI.Task.FORMS);

type CreateChannelOverrides = Partial<NI.Task.AOChannel>;

const createChannel = (
  type: NI.Task.AOChannelType,
  port: number,
  overrides: CreateChannelOverrides = {},
): NI.Task.AOChannel =>
  ({
    ...NI.Task.createAOChannel(type),
    key: id.create(),
    port,
    ...(type === "ao_func_gen" ? null : { cmdChannelName: `cmd_${type}_${port}` }),
    ...overrides,
  }) as NI.Task.AOChannel;

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<NI.Task.AnalogWriteSchemas> = {
  name: "NI analog write task",
  type: NI.Task.ANALOG_WRITE_TYPE,
  config: NI.Task.ANALOG_WRITE_SCHEMAS.config.parse({}),
};

const createDraft = async (
  config: task.Payload<NI.Task.AnalogWriteSchemas>["config"],
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, NI.Task.ANALOG_WRITE_SCHEMAS, {
    renameIfTaken: true,
  });

const renderAnalogWrite = async (
  config: task.Payload<NI.Task.AnalogWriteSchemas>["config"],
) => {
  const draft = await createDraft(config);
  const rendered = await renderNITaskForm(NI.Task.FORMS[NI.Task.ANALOG_WRITE_TYPE], {
    client,
    taskKey: draft.key,
  });
  return { ...rendered, draft };
};

const commanded = (channels: NI.Task.AOChannel[]) =>
  channels.filter((c) => !NI.Task.isGenerated(c));

// Channels without a device of their own take the given one.
const createConfig = (channels: NI.Task.AOChannel[], device?: string) => ({
  ...NI.Task.ANALOG_WRITE_SCHEMAS.config.parse({}),
  channels: channels.map((c) => ({ ...c, device: c.device ?? device })),
});

describe("AnalogWrite", () => {
  it("should name the port of a channel whose name the Core refuses", async () => {
    const dev = await createNIDevice(client, { hardware: createHardware() });
    const { container } = await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_voltage", 0),
          createChannel("ao_voltage", 1, { cmdChannelName: "tank..pressure" }),
        ],
        dev.key,
      ),
    );
    await clickFailedDeploy(container);
    await expectNameError(
      "pressure",
      /^ao1 command name: a folder in 'tank\.\.' has no name/i,
    );
  });

  it("should render the detail form for every channel type as it is selected", async () => {
    const cases: [NI.Task.AOChannelType, string][] = [
      ["ao_current", "Range"],
      ["ao_func_gen", "Frequency"],
      ["ao_voltage", "Scaling"],
    ];
    await renderAnalogWrite(
      createConfig(cases.map(([type], i) => createChannel(type, i))),
    );
    for (const [i, [type, distinguishingLabel]] of cases.entries()) {
      fireEvent.click(await findChannelListItem(String(i)));
      await waitFor(
        () =>
          expect(
            screen.getAllByText(distinguishingLabel).length,
            `detail form for ${type} did not render "${distinguishingLabel}"`,
          ).toBeGreaterThan(0),
        { onTimeout: (e) => new Error(`${type}: ${e.message}`) },
      );
    }
  });

  it("should name each end of a range", async () => {
    await renderAnalogWrite(createConfig([createChannel("ao_current", 0)]));
    fireEvent.click(await findChannelListItem("cmd_ao_current_0"));
    expect(await screen.findByRole("textbox", { name: "Minimum value" })).toBeTruthy();
    expect(screen.getByRole("textbox", { name: "Maximum value" })).toBeTruthy();
  });

  it("should set the range from a range of the device", async () => {
    const hardware = createHardware();
    hardware.aoVoltageRanges = [
      { lower: -10, upper: 10 },
      { lower: 0, upper: 5 },
    ];
    const dev = await createNIDevice(client, { hardware });
    await renderAnalogWrite(
      createConfig(
        [createChannel("ao_voltage", 0, { range: { lower: -10, upper: 10 } })],
        dev.key,
      ),
    );
    fireEvent.click(await findChannelListItem("cmd_ao_voltage_0"));
    await selectFromDropdown("±10 V", "0 to 5 V");
    const min = screen.getByLabelText<HTMLInputElement>("Minimum value");
    await waitFor(() => expect(min.value).toBe("0"));
    expect(screen.getByLabelText<HTMLInputElement>("Maximum value").value).toBe("5");
  });

  it("should switch the function generator wave type when a wave button is clicked", async () => {
    await renderAnalogWrite(createConfig([createChannel("ao_func_gen", 0)]));
    fireEvent.click(await findChannelListItem("0"));
    await screen.findByText("Triangle");
    await waitFor(() => expect(isSelectButtonSelected("Sine")).toBe(true));
    expect(isSelectButtonSelected("Triangle")).toBe(false);
    fireEvent.click(screen.getByText("Triangle"));
    await waitFor(() => expect(isSelectButtonSelected("Triangle")).toBe(true));
    expect(isSelectButtonSelected("Sine")).toBe(false);
  });

  it("should create a function generator at 1 Hz", async () => {
    await renderAnalogWrite(createConfig([createChannel("ao_func_gen", 0)]));
    fireEvent.click(await findChannelListItem("0"));
    const input = await screen.findByLabelText<HTMLInputElement>("Frequency");
    expect(input.value).toBe("1");
  });

  it("should name the frequency field when the frequency is not positive", async () => {
    await renderAnalogWrite(createConfig([createChannel("ao_func_gen", 0)]));
    fireEvent.click(await findChannelListItem("0"));
    const input = await screen.findByLabelText<HTMLInputElement>("Frequency");
    fireEvent.change(input, { target: { value: "0" } });
    fireEvent.blur(input);
    expect(await screen.findByText("Frequency must be greater than 0 Hz")).toBeTruthy();
  });

  it("should swap the channel to the newly selected type", async () => {
    await renderAnalogWrite(createConfig([createChannel("ao_voltage", 2)]));
    fireEvent.click(await findChannelListItem("cmd_ao_voltage_2"));
    await screen.findByText("Scaling");
    await selectFromDropdown("Voltage", "Function generator");
    await waitFor(() => expect(screen.getByText("Frequency")).toBeTruthy());
    expect(screen.queryByText("Scaling")).toBeNull();
    await selectFromDropdown("Function generator", "Voltage");
    await screen.findByText("Scaling");
  });

  it("should create command and state channels", async () => {
    const dev = await createNIDevice(client);
    const rendered = await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_voltage", 0, {
            cmdChannelName: "",
            stateChannelName: "",
          }),
        ],
        dev.key,
      ),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
    const created = await client.tasks.retrieve({
      key: rendered.draft.key,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
    });
    expect(created.type).toBe(NI.Task.ANALOG_WRITE_TYPE);
    expect(created.rack).toBe(dev.rack);
    const [c0] = commanded(created.config.channels);
    expect(c0.cmdChannel).not.toBe(0);
    expect(c0.stateChannel).not.toBe(0);

    const identifier = dev.identifier;
    const cmd = await client.channels.retrieve(c0.cmdChannel);
    expect(cmd.name).toBe(`${identifier}_ao_0_cmd`);
    const state = await client.channels.retrieve(c0.stateChannel);
    expect(state.name).toBe(`${identifier}_ao_0_state`);
  });

  it("should create no channels for a task of function generators", async () => {
    const dev = await createNIDevice(client);
    const rendered = await renderAnalogWrite(
      createConfig([createChannel("ao_func_gen", 0)], dev.key),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
    const created = await client.tasks.retrieve({
      key: rendered.draft.key,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
    });
    expect(created.config.channels[0]).not.toHaveProperty("cmdChannel");
  });

  it("should create channels only for the commanded channels of a mixed task", async () => {
    const dev = await createNIDevice(client);
    const rendered = await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_func_gen", 0),
          createChannel("ao_voltage", 1, { cmdChannelName: "" }),
        ],
        dev.key,
      ),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
    const created = await client.tasks.retrieve({
      key: rendered.draft.key,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
    });
    const [generator, voltage] = created.config.channels;
    expect(generator).not.toHaveProperty("cmdChannel");
    expect(voltage).not.toHaveProperty("cmdChannel", 0);
    expect(voltage).not.toHaveProperty("stateChannel", 0);
  });

  it("should use custom command and state channel names when provided", async () => {
    const dev = await createNIDevice(client);
    const cmdName = uniqueName("ao_cmd");
    const stateName = uniqueName("ao_state");
    const rendered = await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_voltage", 0, {
            cmdChannelName: cmdName,
            stateChannelName: stateName,
          }),
        ],
        dev.key,
      ),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
    const created = await client.tasks.retrieve({
      key: rendered.draft.key,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
    });
    const [c0] = commanded(created.config.channels);
    const cmd = await client.channels.retrieve(c0.cmdChannel);
    expect(cmd.name).toBe(cmdName);
    const state = await client.channels.retrieve(c0.stateChannel);
    expect(state.name).toBe(stateName);
  });

  it("should command and report on the channels that the user picks", async () => {
    const create = async () =>
      await client.channels.create({
        name: uniqueName("ao_pick"),
        dataType: "float32",
      });
    const [cmd, state] = [await create(), await create()];
    const dev = await createNIDevice(client);
    const { container, draft } = await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 0)], dev.key),
    );
    await pickChannel(await findSectionSelect("Command channel"), cmd.name);
    await pickChannel(await findSectionSelect("State channel"), state.name);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    expect(config.channels[0]).toMatchObject({
      cmdChannel: cmd.key,
      stateChannel: state.key,
    });
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogWrite,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });
});

describe("AnalogWrite devices", () => {
  const createDevice = async (rack?: number) =>
    await createNIDevice(client, { rack, hardware: createHardware() });

  it("should create the channels of each device on deploy", async () => {
    const a = await createDevice();
    const b = await createDevice(a.rack);
    // Each takes its device's default names, so the two do not collide.
    const unnamed = { cmdChannelName: "", stateChannelName: "" };
    const rendered = await renderAnalogWrite(
      createConfig([
        createChannel("ao_voltage", 0, { device: a.key, ...unnamed }),
        createChannel("ao_voltage", 0, { device: b.key, ...unnamed }),
      ]),
    );
    const { config } = await deployAndAwaitTask(
      client,
      rendered.container,
      rendered.draft.key,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    const [onA, onB] = commanded(config.channels);
    expect(onA.cmdChannel).not.toBe(onB.cmdChannel);
    const nameOf = async (key: number) => (await client.channels.retrieve(key)).name;
    expect(await nameOf(onA.cmdChannel)).toBe(`${a.identifier}_ao_0_cmd`);
    expect(await nameOf(onB.cmdChannel)).toBe(`${b.identifier}_ao_0_cmd`);
  });

  it("should add a channel on the device whose port map is clicked", async () => {
    const a = await createDevice();
    const b = await createDevice(a.rack);
    const { draft } = await renderAnalogWrite(
      createConfig([
        createChannel("ao_voltage", 0, { device: a.key }),
        createChannel("ao_voltage", 0, { device: b.key }),
      ]),
    );
    fireEvent.click(await screen.findByText("Ports"));
    const grid = await screen.findByRole("group", { name: `${b.name} ports` });
    expect(screen.getByRole("group", { name: `${a.name} ports` })).toBeTruthy();
    fireEvent.click(within(grid).getByRole("button", { name: "ao1" }));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
      });
      expect(saved.config.channels.map(({ device, port }) => [device, port])).toEqual([
        [a.key, 0],
        [b.key, 0],
        [b.key, 1],
      ]);
    });
  });
});

describe("AnalogWrite channel names", () => {
  it("should show the names deploying gives each channel in the list", async () => {
    const dev = await createNIDevice(client);
    const { identifier } = dev;
    await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 1, { cmdChannelName: "" })], dev.key),
    );
    const item = await findChannelListItem(`${identifier}_ao_1_cmd`);
    expect(within(item).getByText(`${identifier}_ao_1_state`)).toBeTruthy();
  });

  it("should rename the channels in the list when the device's identifier changes", async () => {
    const dev = await createNIDevice(client);
    await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 1, { cmdChannelName: "" })], dev.key),
    );
    await findChannelListItem(`${dev.identifier}_ao_1_cmd`);
    const identifier = id.create();
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({ path: ["identifier"], value: identifier }),
    );
    expect(await findChannelListItem(`${identifier}_ao_1_cmd`)).toBeTruthy();
  });
});

describe("AnalogWrite function generators", () => {
  it("should show no channel names in the list or the details", async () => {
    const dev = await createNIDevice(client);
    const { identifier } = dev;
    await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_func_gen", 0),
          createChannel("ao_voltage", 1, { cmdChannelName: "" }),
        ],
        dev.key,
      ),
    );
    await findChannelListItem(`${identifier}_ao_1_cmd`);
    expect(screen.queryByText(`${identifier}_ao_0_cmd`)).toBeNull();
    expect(screen.queryByText(`${identifier}_ao_0_state`)).toBeNull();
  });

  it("should offer no channel renames in the context menu", async () => {
    await renderAnalogWrite(
      createConfig([
        createChannel("ao_func_gen", 0),
        createChannel("ao_voltage", 1, { cmdChannelName: "named_cmd" }),
      ]),
    );
    fireEvent.contextMenu(await findChannelListItem("named_cmd"));
    await screen.findByText("Rename command channel");
    fireEvent.contextMenu(await findChannelListItem("0"));
    await waitFor(() =>
      expect(screen.queryByText("Rename command channel")).toBeNull(),
    );
  });

  it("should name a function generator by its type in the ports", async () => {
    const dev = await createNIDevice(client, {
      hardware: createHardware(),
    });
    const { identifier } = dev;
    await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_func_gen", 0),
          createChannel("ao_voltage", 0, { cmdChannelName: "" }),
        ],
        dev.key,
      ),
    );
    fireEvent.click(await screen.findByText("Ports"));
    const grid = await screen.findByRole("group", { name: `${dev.name} ports` });
    const cell = within(grid).getByRole("button", { name: "ao0" });
    fireEvent.pointerOver(cell, { pointerType: "mouse" });
    expect(
      await screen.findByText(
        `ao0 is used by Function generator and ${identifier}_ao_0_cmd`,
      ),
    ).toBeTruthy();
  });

  it("should clear the channel names when the type becomes function generator", async () => {
    await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 2, { cmdChannelName: "named_cmd" })]),
    );
    fireEvent.click(await findChannelListItem("named_cmd"));
    await screen.findByText("Scaling");
    await selectFromDropdown("Voltage", "Function generator");
    await waitFor(() => expect(screen.queryByText("named_cmd")).toBeNull());
    await selectFromDropdown("Function generator", "Voltage");
    await screen.findByText("Scaling");
    // The last answer of the Core shows until the next one.
    await waitFor(() => expect(screen.queryByText("named_cmd")).toBeNull());
  });
});

describe("AnalogWrite ports", () => {
  it.each([
    ["ao_voltage", 20],
    ["ao_current", 0.5],
  ] as const)("should mark a %s channel outside every range", async (type, maxVal) => {
    const dev = await createNIDevice(client, {
      hardware: createHardware(),
    });
    await renderAnalogWrite(
      createConfig(
        [createChannel(type, 0, { range: { lower: 0, upper: maxVal } })],
        dev.key,
      ),
    );
    await waitFor(() =>
      expect(screen.getByLabelText("Maximum value").getAttribute("aria-invalid")).toBe(
        "true",
      ),
    );
  });

  it("should check the range of a scaled channel in the units of the port", async () => {
    const s = await createScale(client);
    const dev = await createNIDevice(client, { hardware: createHardware() });
    await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_voltage", 0, {
            range: { lower: 0, upper: 100 },
            scale: s.key,
          }),
        ],
        dev.key,
      ),
    );
    const max = await screen.findByLabelText("Maximum value");
    await waitFor(() => expect(max.getAttribute("aria-invalid")).toBe("true"));
    expect(
      await screen.findByText("The device has no range from 0 to 100 V"),
    ).toBeTruthy();
  });

  it("should give a channel switched to current the device's current range", async () => {
    const hardware = createHardware();
    hardware.analogOutputs[0].types.push("ao_current");
    const dev = await createNIDevice(client, { hardware });
    await renderAnalogWrite(createConfig([createChannel("ao_voltage", 0)], dev.key));
    fireEvent.click(await findChannelListItem("cmd_ao_voltage_0"));
    await selectFromDropdown("Voltage", "Current");
    const max = await screen.findByLabelText<HTMLInputElement>("Maximum value");
    await waitFor(() => expect(max.value).toBe("0.02"));
    expect(screen.getByLabelText<HTMLInputElement>("Minimum value").value).toBe("0");
    expect(max.getAttribute("aria-invalid")).not.toBe("true");
  });

  it("should keep the scale of a channel switched to current and warn about its unit", async () => {
    const hardware = createHardware();
    hardware.analogOutputs[0].types.push("ao_current");
    const dev = await createNIDevice(client, { hardware });
    const s = await createScale(client);
    await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 0, { scale: s.key })], dev.key),
    );
    fireEvent.click(await findChannelListItem("cmd_ao_voltage_0"));
    await selectFromDropdown("Voltage", "Current");
    expect(
      await screen.findByText(`${s.name} takes V, but this signal is in A`),
    ).toBeTruthy();
    const max = screen.getByLabelText<HTMLInputElement>("Maximum value");
    await waitFor(() => expect(max.value).toBe("0.02"));
  });

  it("should deploy a channel on a port that does not report its types", async () => {
    const hardware = createHardware();
    hardware.analogOutputs[0] = { ...hardware.analogOutputs[0], types: [] };
    const dev = await createNIDevice(client, { hardware });
    const rendered = await renderAnalogWrite(
      createConfig(
        [createChannel("ao_voltage", 0, { cmdChannelName: "", stateChannelName: "" })],
        dev.key,
      ),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
  });
});

describe("AnalogWrite disabled channels", () => {
  it("should deploy and redeploy a disabled channel on a port another channel uses", async () => {
    const dev = await createNIDevice(client);
    const first = await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_voltage", 0, { cmdChannelName: "", disabled: true }),
          createChannel("ao_voltage", 0, { cmdChannelName: "" }),
        ],
        dev.key,
      ),
    );
    const { config } = await deployAndAwaitTask(
      client,
      first.container,
      first.draft.key,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    const [disabled, enabled] = commanded(config.channels);
    expect(disabled).toMatchObject({ cmdChannel: 0, stateChannel: 0 });
    expect(enabled.cmdChannel).not.toBe(0);
    expect(enabled.stateChannel).not.toBe(0);
    first.unmount();
    const second = await renderAnalogWrite(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
  });
});

describe("AnalogWrite range units", () => {
  it.each([
    ["ao_voltage", "V"],
    ["ao_current", "A"],
  ] as const)("should show a %s range in %s", async (type, unit) => {
    await renderAnalogWrite(createConfig([createChannel(type, 0)]));
    fireEvent.click(await findChannelListItem(`cmd_${type}_0`));
    await waitFor(() => expect(screen.getAllByText(unit)).toHaveLength(2));
  });

  it("should convert a voltage range typed in another unit", async () => {
    await renderAnalogWrite(createConfig([createChannel("ao_voltage", 0)]));
    fireEvent.click(await findChannelListItem("cmd_ao_voltage_0"));
    const min = await screen.findByLabelText<HTMLInputElement>("Minimum value");
    commitFieldInput(min, "500 mV");
    await waitFor(() => expect(min.value).toBe("0.5"));
  });
});

describe("AnalogWrite scales", () => {
  it.each([
    ["ao_voltage", { lower: 0, upper: 5 }, "V"],
    ["ao_current", { lower: 0, upper: 0.02 }, "A"],
  ] as const)(
    "should start a new scale of an %s channel at its range",
    async (type, range, unit) => {
      const { draft } = await renderAnalogWrite(
        createConfig([createChannel(type, 0, { range })]),
      );
      fireEvent.click(await findChannelListItem(`cmd_${type}_0`));
      await awaitChannelSlots(client, draft.key);
      await clickNewScale();
      const s = await awaitScaleOf(client, draft.key);
      expect(s.name).toMatch(new RegExp(`^cmd_${type}_0`));
      expect(s.rawUnit).toBe(unit);
      expect(s.curve).toMatchObject({ type: "map", raw: range });
    },
  );

  it("should offer no scale for a function generator", async () => {
    await renderAnalogWrite(createConfig([createChannel("ao_func_gen", 0)]));
    fireEvent.click(await findChannelListItem("0"));
    expect(await screen.findByText("Frequency")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Library scale/ })).toBeNull();
  });

  it("should name the scale in the redeploy tooltip", async () => {
    const s = await createScale(client);
    const { draft } = await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 0, { scale: s.key })]),
    );
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      `This task, its device, or the scale ${s.name} changed since deploy. Redeploy to apply.`,
    );
  });
});
