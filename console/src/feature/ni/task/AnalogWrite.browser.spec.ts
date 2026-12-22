// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { settleMath } from "@synnaxlabs/lyra/testutil";
import { id, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { NI } from "@/feature/ni";
import {
  createHardware,
  createNIDevice,
  renderNITaskForm,
} from "@/feature/ni/task/testutil";
import {
  clickFailedDeploy,
  commitFieldInput,
  createWithHook,
  deployAndAwaitTask,
  findChannelListItem,
  preloadForms,
  selectFromDropdown,
} from "@/platform/task/testutil";
import { findDialogTriggerByText, isSelectButtonSelected } from "@/testutil";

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
) => await client.tasks.create({ ...ZERO_DRAFT, config }, NI.Task.ANALOG_WRITE_SCHEMAS);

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
  it("should render the detail form for every channel type as it is selected", async () => {
    const cases: [NI.Task.AOChannelType, string][] = [
      ["ao_current", "Range"],
      ["ao_func_gen", "Frequency"],
      ["ao_voltage", "Custom scaling"],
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
    await screen.findByText("Custom scaling");
    await selectFromDropdown("Voltage", "Function generator");
    await waitFor(() => expect(screen.getByText("Frequency")).toBeTruthy());
    expect(screen.queryByText("Custom scaling")).toBeNull();
    await selectFromDropdown("Function generator", "Voltage");
    await screen.findByText("Custom scaling");
  });

  it("should create command and state channels and update the device", async () => {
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
    const cmdIndex = await client.channels.retrieve(cmd.index);
    expect(cmdIndex.name).toBe(`${identifier}_ao_0_cmd_time`);
    expect(cmdIndex.isIndex).toBe(true);

    const [updated] = await NI.Device.retrieveTargets(
      client,
      [dev.key],
      "analogOutput",
    );
    expect(updated.channels.channels["0"]).toEqual({
      command: c0.cmdChannel,
      state: c0.stateChannel,
    });
    const stateIndex = await client.channels.retrieve(state.index);
    expect(stateIndex.name).toBe(`${identifier}_ao_state_time`);
  });

  it("should deploy after a failed deploy that created command indexes", async () => {
    const dev = await createNIDevice(client);
    const cmdChannelName = uniqueName("ao_cmd");
    const taken = await client.channels.create({
      name: cmdChannelName,
      dataType: "float32",
      virtual: true,
    });
    const rendered = await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 0, { cmdChannelName })], dev.key),
    );
    await clickFailedDeploy(rendered.container);
    await client.channels.delete(taken.key);
    const { config } = await deployAndAwaitTask(
      client,
      rendered.container,
      rendered.draft.key,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    const [c0] = commanded(config.channels);
    expect(c0.cmdChannel).not.toBe(0);
  });

  it("should deploy after a lost connection left the command index", async () => {
    const dev = await createNIDevice(client);
    const cmdChannelName = uniqueName("ao_cmd");
    const taken = await client.channels.create({
      name: cmdChannelName,
      dataType: "float32",
      virtual: true,
    });
    const { container, draft } = await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 0, { cmdChannelName })], dev.key),
    );
    const lost = [
      vi
        .spyOn(client.channels, "delete")
        .mockRejectedValueOnce(new Error("the connection is lost")),
      // The failed cleanup logs its error.
      vi.spyOn(console, "error").mockImplementation(() => {}),
    ];
    onTestFinished(() => lost.forEach((spy) => spy.mockRestore()));
    await clickFailedDeploy(container);
    const left = await client.channels.retrieve(`${cmdChannelName}_time`);
    await client.channels.delete(taken.key);
    await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    const cmd = await client.channels.retrieve(cmdChannelName);
    expect(cmd.index).toBe(left.key);
  });

  it("should deploy after a lost connection left every new channel", async () => {
    const dev = await createNIDevice(client);
    const cmdChannelName = uniqueName("ao_cmd");
    const { container, draft } = await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 0, { cmdChannelName })], dev.key),
    );
    const lost = vi
      .spyOn(client.ni.devices, "dispatch")
      .mockRejectedValueOnce(new Error("the connection is lost"));
    onTestFinished(() => lost.mockRestore());
    await clickFailedDeploy(container);
    const left = await client.channels.retrieve(cmdChannelName);
    await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    const [target] = await NI.Device.retrieveTargets(client, [dev.key], "analogOutput");
    const [pair] = Object.values(target.channels.channels);
    expect(pair.command).toBe(left.key);
    expect(pair.state).not.toBe(0);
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
    const [updated] = await NI.Device.retrieveTargets(
      client,
      [dev.key],
      "analogOutput",
    );
    expect(updated.channels.channels).toEqual({});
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
    const [updated] = await NI.Device.retrieveTargets(
      client,
      [dev.key],
      "analogOutput",
    );
    expect(Object.keys(updated.channels.channels)).toEqual(["1"]);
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
    const cmdIndex = await client.channels.retrieve(cmd.index);
    expect(cmdIndex.name).toBe(`${cmdName}_time`);
  });

  it("should bind a new entry to the channel the device already maps", async () => {
    const dev = await createNIDevice(client);
    const config = createConfig(
      [createChannel("ao_voltage", 0, { cmdChannelName: "", stateChannelName: "" })],
      dev.key,
    );
    const first = await renderAnalogWrite(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
    });
    first.unmount();
    const [bound] = commanded(firstTask.config.channels);
    const cmd = await client.channels.retrieve(bound.cmdChannel);
    const second = await renderAnalogWrite(config);
    await findChannelListItem(cmd.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
      });
      const [rebound] = commanded(saved.config.channels);
      expect(rebound.cmdChannel).toBe(bound.cmdChannel);
      expect(rebound.stateChannel).toBe(bound.stateChannel);
    });
  });

  it("should reuse existing channels when redeployed", async () => {
    const dev = await createNIDevice(client);
    const config = createConfig(
      [
        createChannel("ao_voltage", 0, {
          cmdChannelName: "",
          stateChannelName: "",
        }),
      ],
      dev.key,
    );
    const first = await renderAnalogWrite(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
    });
    first.unmount();
    const second = await renderAnalogWrite(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
    await waitFor(async () => {
      const again = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
      });
      const [reused] = commanded(again.config.channels);
      const [original] = commanded(firstTask.config.channels);
      expect(reused.cmdChannel).toBe(original.cmdChannel);
      expect(reused.stateChannel).toBe(original.stateChannel);
    });
  });

  // The command channels hold indexes of their own, so a new state index must leave
  // them bound. Recreating them fails on their names, which they still hold.
  it("should keep the command channels when the state index is recreated", async () => {
    const dev = await createNIDevice(client);
    const config = createConfig(
      [createChannel("ao_voltage", 0, { cmdChannelName: "", stateChannelName: "" })],
      dev.key,
    );
    const first = await renderAnalogWrite(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
    });
    first.unmount();
    const [original] = commanded(firstTask.config.channels);
    const { index: stateIndex } = await client.channels.retrieve(original.stateChannel);
    await client.tasks.delete(first.draft.key);
    // The Core refuses to delete a channel that the device holds, so clear it first.
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({
        path: ["analog_output"],
        value: { 0: { command: original.cmdChannel } },
      }),
    );
    await client.channels.delete(original.stateChannel);
    await client.channels.delete(stateIndex);
    const second = await renderAnalogWrite(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
    await waitFor(async () => {
      const again = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.ANALOG_WRITE_SCHEMAS,
      });
      const [reused] = commanded(again.config.channels);
      expect(reused.cmdChannel).toBe(original.cmdChannel);
      expect(reused.stateChannel).not.toBe(original.stateChannel);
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

  it("should create the state index and channels of each device on deploy", async () => {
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
    const targets = await NI.Device.retrieveTargets(
      client,
      [a.key, b.key],
      "analogOutput",
    );
    const target = (key: string) => {
      const found = targets.find((t) => t.key === key);
      if (found == null) throw new Error(`expected the target of ${key}`);
      return found.channels;
    };
    expect(target(a.key).channels["0"]).toEqual({
      command: onA.cmdChannel,
      state: onA.stateChannel,
    });
    expect(target(b.key).channels["0"]).toEqual({
      command: onB.cmdChannel,
      state: onB.stateChannel,
    });
    const [stateA, stateB] = await client.channels.retrieve([
      onA.stateChannel,
      onB.stateChannel,
    ]);
    expect(stateA.index).not.toBe(stateB.index);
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

  it("should not skip a disabled channel on the port of a function generator", async () => {
    await renderAnalogWrite(
      createConfig([
        createChannel("ao_func_gen", 0),
        createChannel("ao_voltage", 0, { cmdChannelName: "named_cmd", disabled: true }),
      ]),
    );
    await findChannelListItem("named_cmd");
    expect(screen.getAllByRole("img", { name: "New channel" })).not.toHaveLength(0);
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
    await screen.findByText("Custom scaling");
    await selectFromDropdown("Voltage", "Function generator");
    await waitFor(() => expect(screen.queryByText("named_cmd")).toBeNull());
    await selectFromDropdown("Function generator", "Voltage");
    await screen.findByText("Custom scaling");
    expect(screen.queryByText("named_cmd")).toBeNull();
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

  it("should mark a scaled voltage channel that maps past every range", async () => {
    const dev = await createNIDevice(client, {
      hardware: createHardware(),
    });
    const customScale: NI.Task.Scale = {
      type: "linear",
      slope: 2,
      yIntercept: 0,
      preScaledUnits: "Volts",
      scaledUnits: "psi",
    };
    await renderAnalogWrite(
      createConfig(
        [
          createChannel("ao_voltage", 0, {
            range: { lower: 0, upper: 30 },
            customScale,
          }),
        ],
        dev.key,
      ),
    );
    await waitFor(() =>
      expect(screen.getByLabelText("Maximum value").getAttribute("aria-invalid")).toBe(
        "true",
      ),
    );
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

  it("should keep the range of a scaled channel switched to current", async () => {
    const hardware = createHardware();
    hardware.analogOutputs[0].types.push("ao_current");
    const dev = await createNIDevice(client, { hardware });
    const scaled = createChannel("ao_voltage", 0, {
      range: { lower: 0, upper: 100 },
      customScale: {
        type: "linear",
        slope: 10,
        yIntercept: 0,
        preScaledUnits: "Volts",
        scaledUnits: "Volts",
      },
    });
    await renderAnalogWrite(createConfig([scaled], dev.key));
    fireEvent.click(await findChannelListItem("cmd_ao_voltage_0"));
    await selectFromDropdown("Voltage", "Current");
    await findDialogTriggerByText("Current");
    expect(screen.getByLabelText<HTMLInputElement>("Minimum value").value).toBe("0");
    expect(screen.getByLabelText<HTMLInputElement>("Maximum value").value).toBe("100");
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
    expect(enabled.cmdChannel).toBe(disabled.cmdChannel);
    expect(enabled.stateChannel).toBe(disabled.stateChannel);
    first.unmount();
    const second = await renderAnalogWrite(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
  });
});

describe("AnalogWrite range units", () => {
  const PSI_SCALE: NI.Task.Scale = {
    type: "linear",
    slope: 10,
    yIntercept: 0,
    preScaledUnits: "Volts",
    scaledUnits: "psi",
  };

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

  it("should show a scaled range in the scaled units and revert a typed unit", async () => {
    await renderAnalogWrite(
      createConfig([createChannel("ao_voltage", 0, { customScale: PSI_SCALE })]),
    );
    fireEvent.click(await findChannelListItem("cmd_ao_voltage_0"));
    const min = await screen.findByLabelText<HTMLInputElement>("Minimum value");
    await waitFor(() => expect(screen.getAllByText("psi")).toHaveLength(2));
    commitFieldInput(min, "500 mV");
    await settleMath();
    expect(min.value).toBe("0");
  });
});

describe("AnalogWrite state index", () => {
  const deploy = async (device: string, ports: number[]) => {
    const { container, draft, unmount } = await renderAnalogWrite(
      createConfig(
        ports.map((port) =>
          createChannel("ao_voltage", port, { cmdChannelName: uniqueName("ao_cmd") }),
        ),
        device,
      ),
    );
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.ANALOG_WRITE_SCHEMAS,
    );
    unmount();
    return { key: draft.key, channels: config.channels };
  };

  const failDeploy = async (device: string, ports: number[], index: string) => {
    const { container, unmount } = await renderAnalogWrite(
      createConfig(
        ports.map((port) =>
          createChannel("ao_voltage", port, { cmdChannelName: uniqueName("ao_cmd") }),
        ),
        device,
      ),
    );
    await clickFailedDeploy(container);
    await screen.findByText(
      new RegExp(`A channel named ${index} already exists. Rename or delete it`),
    );
    unmount();
  };

  it("should give a new port the state index after the index is renamed", async () => {
    const dev = await createNIDevice(client);
    const first = await deploy(dev.key, [0]);
    const state0 = await client.channels.retrieve(
      commanded(first.channels)[0].stateChannel,
    );
    await client.channels.rename(state0.index, `${dev.identifier}_ao_clock`);
    const second = await deploy(dev.key, [0, 1]);
    const state1 = await client.channels.retrieve(
      commanded(second.channels)[1].stateChannel,
    );
    expect(state1.index).toBe(state0.index);
    expect(
      await client.channels.retrieve({ name: [`${dev.identifier}_ao_state_time`] }),
    ).toEqual([]);
  });

  it("should name the state index when every state channel on it is deleted", async () => {
    const dev = await createNIDevice(client);
    const name = `${dev.identifier}_ao_state_time`;
    const first = await deploy(dev.key, [0]);
    const [{ cmdChannel, stateChannel }] = commanded(first.channels);
    const state = await client.channels.retrieve(stateChannel);
    await client.tasks.delete(first.key);
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({ path: ["analog_output"], value: { 0: { command: cmdChannel } } }),
    );
    await client.write(TimeStamp.now(), { [state.index]: [TimeStamp.now()] });
    await client.channels.delete(stateChannel);
    await failDeploy(dev.key, [0], name);
    expect((await client.channels.retrieve(state.index)).name).toBe(name);
  });

  it("should refuse a second device with the same identifier", async () => {
    const dev = await createNIDevice(client);
    const other = await createNIDevice(client, { identifier: dev.identifier });
    const name = `${dev.identifier}_ao_state_time`;
    const first = await deploy(dev.key, [0]);
    const state = await client.channels.retrieve(
      commanded(first.channels)[0].stateChannel,
    );
    await failDeploy(other.key, [0], name);
    expect((await client.channels.retrieve(state.index)).name).toBe(name);
    const stored = await client.ni.devices.retrieve({ key: other.key });
    expect(stored.analogOutput).toEqual({});
  });
});
