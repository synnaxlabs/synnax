// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni, type rack, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { settleMath } from "@synnaxlabs/lyra/testutil";
import { id, sleep, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { assert, describe, expect, it, onTestFinished, vi } from "vitest";

import { NI } from "@/feature/ni";
import {
  createHardware,
  createNIDevice,
  createTypedNIDevice,
  renderNITaskForm,
} from "@/feature/ni/task/testutil";
import {
  awaitTare,
  clickDeploy,
  clickFailedDeploy,
  commitFieldInput,
  createWithHook,
  deployAndAwaitTask,
  findChannelListItem,
  getAddChannelButton,
  preloadForms,
  reportTaskRunning,
  selectFromDropdown,
} from "@/platform/task/testutil";
import {
  findDialogTriggerByText,
  findIconButton,
  getIconButton,
  getInputTable,
  getLabeledInput,
} from "@/testutil";

const client = createTestClient();

await preloadForms(NI.Task.FORMS);

type CreateChannelOverrides = Partial<NI.Task.AIChannel>;

const createChannel = (
  type: NI.Task.AIChannelType,
  port: number,
  overrides: CreateChannelOverrides = {},
): NI.Task.AIChannel =>
  ({
    ...NI.Task.createAIChannel(type),
    key: id.create(),
    port,
    ...overrides,
  }) as NI.Task.AIChannel;

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<NI.Task.AnalogReadSchemas> = {
  name: "NI analog read task",
  type: NI.Task.ANALOG_READ_TYPE,
  config: NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
};

const createDraft = async (config: task.Payload<NI.Task.AnalogReadSchemas>["config"]) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, NI.Task.ANALOG_READ_SCHEMAS);

const renderAnalogRead = async (
  config: task.Payload<NI.Task.AnalogReadSchemas>["config"],
) => {
  const draft = await createDraft(config);
  const rendered = await renderNITaskForm(NI.Task.FORMS[NI.Task.ANALOG_READ_TYPE], {
    client,
    taskKey: draft.key,
  });
  return { ...rendered, draft };
};

describe("AnalogRead", () => {
  it("should tare a float channel from its button while the task runs", async () => {
    const dev = await createNIDevice(client);
    const float = await client.channels.create({
      name: uniqueName("tare"),
      dataType: "float32",
      virtual: true,
    });
    const draft = await createDraft({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_voltage", 0, { device: dev.key, channel: float.key }),
      ],
    });
    await reportTaskRunning(client, draft);
    const args = await awaitTare(client, draft.key, async () => {
      const { container } = await renderNITaskForm(
        NI.Task.FORMS[NI.Task.ANALOG_READ_TYPE],
        {
          client,
          taskKey: draft.key,
        },
      );
      fireEvent.click(await findIconButton(container, "tare"));
    });
    expect(args).toEqual({ keys: [float.key] });
  });

  it("should deploy after a lost connection left the new channels", async () => {
    const dev = await createNIDevice(client);
    const { container, draft } = await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 0, { device: dev.key })],
    });
    const lost = vi
      .spyOn(client.ni.devices, "dispatch")
      .mockRejectedValueOnce(new Error("the connection is lost"));
    onTestFinished(() => lost.mockRestore());
    await clickFailedDeploy(container);
    const left = await client.channels.retrieve(`${dev.identifier}_ai_time`);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.ANALOG_READ_SCHEMAS,
    );
    const ch = await client.channels.retrieve(config.channels[0].channel);
    expect(ch.index).toBe(left.key);
  });

  it("should seed a voltage channel bound to the device on the task row", async () => {
    const dev = await createNIDevice(client);
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 0, { device: dev.key })],
    });
    await waitFor(() =>
      expect(screen.getByText("Terminal configuration")).toBeTruthy(),
    );
    await findDialogTriggerByText(dev.name);
  });

  it("should show NA in the port cell of the portless built-in temperature channel", async () => {
    const dev = await createNIDevice(client);
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_voltage", 3, { device: dev.key }),
        {
          ...NI.Task.createAIChannel("ai_temp_builtin"),
          key: id.create(),
          device: dev.key,
        },
      ],
    });
    await findChannelListItem("3");
    await findChannelListItem("NA");
  });

  it("should render the detail form for every channel type as it is selected", async () => {
    const cases: [NI.Task.AIChannelType, string][] = [
      ["ai_accel", "Current excitation source"],
      ["ai_accel_4_wire_dc_voltage", "Use excitation for scaling"],
      ["ai_accel_charge", "Acceleration units"],
      ["ai_bridge", "Nominal bridge resistance"],
      ["ai_charge", "Charge units"],
      ["ai_current", "Shunt resistor location"],
      ["ai_current_rms", "Shunt resistor location"],
      ["ai_force_bridge_polynomial", "Forward coefficients"],
      ["ai_force_bridge_table", "Force units"],
      ["ai_force_bridge_two_point_lin", "Physical value one"],
      ["ai_force_iepe", "Current excitation source"],
      ["ai_freq_voltage", "Threshold level"],
      ["ai_microphone", "Microphone sensitivity"],
      ["ai_pressure_bridge_polynomial", "Reverse coefficients"],
      ["ai_pressure_bridge_table", "Pressure units"],
      ["ai_pressure_bridge_two_point_lin", "Electrical value two"],
      ["ai_resistance", "Resistance configuration"],
      ["ai_rtd", "RTD type"],
      ["ai_strain_gauge", "Gage factor"],
      ["ai_temp_builtin", "Temperature units"],
      ["ai_thermistor_iex", "Steinhart-Hart A"],
      ["ai_thermistor_vex", "Reference resistor"],
      ["ai_thermocouple", "Thermocouple type"],
      ["ai_torque_bridge_polynomial", "Forward coefficients"],
      ["ai_torque_bridge_table", "Torque units"],
      ["ai_torque_bridge_two_point_lin", "Electrical value one"],
      ["ai_velocity_iepe", "Velocity units"],
      ["ai_voltage", "Terminal configuration"],
      ["ai_voltage_rms", "Terminal configuration"],
      ["ai_voltage_with_excit", "Use excitation for scaling"],
    ];
    // A generated type without a case here is a type the Console cannot edit.
    expect(new Set(cases.map(([type]) => type))).toEqual(
      new Set(Object.keys(NI.Task.AI_CHANNEL_TYPE_NAMES)),
    );
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: cases.map(([type], i) =>
        createChannel(type, i, { name: `chan_${type}` }),
      ),
    });
    for (const [type, distinguishingLabel] of cases) {
      fireEvent.click(await findChannelListItem(`chan_${type}`));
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

  it("should hide the scale section for unscaled channel types", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_thermocouple", 0, { name: "chan_unscaled" }),
        createChannel("ai_voltage", 1, { name: "chan_scaled" }),
      ],
    });
    fireEvent.click(await screen.findByText("chan_scaled"));
    await waitFor(() => expect(screen.getByText("Custom scaling")).toBeTruthy());
    fireEvent.click(screen.getByText("chan_unscaled"));
    await waitFor(() => expect(screen.getByText("Thermocouple type")).toBeTruthy());
    expect(screen.queryByText("Custom scaling")).toBeNull();
  });

  it("should show the range after the scale, in the scale's units", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_voltage", 0, {
          name: "chan_scaled",
          customScale: {
            type: "linear",
            slope: 10,
            yIntercept: 0,
            preScaledUnits: "Volts",
            scaledUnits: "psi",
          },
        }),
        createChannel("ai_thermocouple", 1, { name: "chan_unscaled", units: "DegC" }),
      ],
    });
    fireEvent.click(await findChannelListItem("chan_scaled"));
    const min = await screen.findByLabelText("Minimum value");
    const position = screen.getByText("Custom scaling").compareDocumentPosition(min);
    expect(position & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getAllByText("psi")).toHaveLength(2);
    fireEvent.click(await findChannelListItem("chan_unscaled"));
    await waitFor(() => expect(screen.getAllByText("°C")).toHaveLength(2));
  });

  it("should show the range of a voltage scaled by excitation as a ratio", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_voltage_with_excit", 0, {
          name: "chan_ratio",
          scaledByExcitation: true,
        }),
      ],
    });
    fireEvent.click(await findChannelListItem("chan_ratio"));
    await waitFor(() => expect(screen.getAllByText("V/V")).toHaveLength(2));
  });

  it("should convert a voltage range typed in another unit", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 0, { name: "chan_volts" })],
    });
    fireEvent.click(await findChannelListItem("chan_volts"));
    const min = await screen.findByLabelText<HTMLInputElement>("Minimum value");
    await waitFor(() => expect(screen.getAllByText("V")).toHaveLength(2));
    commitFieldInput(min, "500 mV");
    await waitFor(() => expect(min.value).toBe("0.5"));
  });

  it("should revert a unit typed into a range in a custom scale's units", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_voltage", 0, {
          name: "chan_scaled",
          customScale: {
            type: "linear",
            slope: 10,
            yIntercept: 0,
            preScaledUnits: "Volts",
            scaledUnits: "psi",
          },
        }),
      ],
    });
    fireEvent.click(await findChannelListItem("chan_scaled"));
    const min = await screen.findByLabelText<HTMLInputElement>("Minimum value");
    const before = min.value;
    commitFieldInput(min, "500 mV");
    await settleMath();
    expect(min.value).toBe(before);
  });

  it("should render the scale form matching each channel's custom scale", async () => {
    const cases = [
      ["linear", "Slope"],
      ["map", "Pre-scaled min"],
      ["polynomial", "Forward coefficients"],
      ["table", "Table CSV"],
    ] as const;
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: cases.map(([scaleType], i) => ({
        ...createChannel("ai_voltage", i, { name: `chan_${scaleType}` }),
        customScale: NI.Task.createScale(scaleType),
      })),
    });
    for (const [scaleType, distinguishingLabel] of cases) {
      fireEvent.click(await findChannelListItem(`chan_${scaleType}`));
      await waitFor(
        () =>
          expect(
            screen.getAllByText(distinguishingLabel).length,
            `scale form for ${scaleType} did not render "${distinguishingLabel}"`,
          ).toBeGreaterThan(0),
        { onTimeout: (e) => new Error(`${scaleType}: ${e.message}`) },
      );
    }
  });

  it("should show and seed the matching CJC field as the CJC source is switched", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_thermocouple", 0, {
          cjc: { source: "const_val", val: 5 },
        }),
      ],
    });
    await screen.findByText("CJC source");
    expect(getLabeledInput("CJC value").value).toBe("5");
    expect(screen.queryByText("CJC port")).toBeNull();
    await selectFromDropdown("Constant value", "Channel");
    await waitFor(() => expect(getLabeledInput("CJC port").value).toBe("0"));
    expect(screen.queryByText("CJC value")).toBeNull();
    // Switching back must re-seed the value to 0, not resurface the stale 5.
    await selectFromDropdown("Channel", "Constant value");
    await waitFor(() => expect(getLabeledInput("CJC value").value).toBe("0"));
    expect(screen.queryByText("CJC port")).toBeNull();
    await selectFromDropdown("Constant value", "Built in");
    await waitFor(() => expect(screen.queryByText("CJC value")).toBeNull());
    expect(screen.queryByText("CJC port")).toBeNull();
  });

  it("should swap the channel to the newly selected type and keep its port", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 3)],
    });
    fireEvent.click(await findDialogTriggerByText("Voltage"));
    fireEvent.click(await screen.findByText("Thermocouple"));
    await waitFor(() => expect(screen.getByText("Thermocouple type")).toBeTruthy());
    expect(screen.queryByText("Terminal configuration")).toBeNull();
    const port = screen.getByDisplayValue("3");
    expect(port).toBeTruthy();
  });

  it("should drop the scale section on a swap to an unscaled type and restore it", async () => {
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 0)],
    });
    await screen.findByText("Custom scaling");
    fireEvent.click(await findDialogTriggerByText("Voltage"));
    fireEvent.click(await screen.findByText("Thermocouple"));
    await waitFor(() => expect(screen.queryByText("Custom scaling")).toBeNull());
    fireEvent.click(await findDialogTriggerByText("Thermocouple"));
    fireEvent.click(await screen.findByText("Voltage"));
    await screen.findByText("Custom scaling");
  });

  it("should create index and data channels, update the device, and save the task", async () => {
    const dev = await createNIDevice(client);
    const namedChannel = uniqueName("ai_named");
    const { container, draft } = await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_voltage", 0, { device: dev.key }),
        createChannel("ai_current", 1, { device: dev.key, name: namedChannel }),
      ],
    });
    await deployAndAwaitTask(client, container, draft.key);
    const created = await client.tasks.retrieve({
      key: draft.key,
      schemas: NI.Task.ANALOG_READ_SCHEMAS,
    });
    expect(created.type).toBe(NI.Task.ANALOG_READ_TYPE);
    expect(created.rack).toBe(dev.rack);
    const [c0, c1] = created.config.channels;
    expect(c0.channel).not.toBe(0);
    expect(c1.channel).not.toBe(0);

    const identifier = dev.identifier;
    const dataChannel = await client.channels.retrieve(c0.channel);
    expect(dataChannel.name).toBe(`${identifier}_ai_0`);
    const named = await client.channels.retrieve(c1.channel);
    expect(named.name).toBe(namedChannel);

    const [updated] = await NI.Device.retrieveTargets(client, [dev.key], "analogInput");
    expect(updated.channels.channels["0"]).toBe(c0.channel);
    expect(updated.channels.channels["1"]).toBe(c1.channel);
    expect(named.index).toBe(dataChannel.index);
    const index = await client.channels.retrieve(dataChannel.index);
    expect(index.name).toBe(`${identifier}_ai_time`);
    expect(index.isIndex).toBe(true);
  });

  it("should persist coefficients added and removed through the polynomial editor", async () => {
    const dev = await createNIDevice(client);
    const { container, draft } = await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [
        createChannel("ai_force_bridge_polynomial", 0, {
          device: dev.key,
          forwardCoeffs: [1, 2, 3],
        }),
      ],
    });
    await screen.findByText("Forward coefficients");
    const forward = getInputTable("Forward coefficients");
    expect(forward.rows).toHaveLength(3);
    fireEvent.click(getIconButton(forward.rows[1], "close"));
    await waitFor(() =>
      expect(getInputTable("Forward coefficients").rows).toHaveLength(2),
    );
    fireEvent.click(getInputTable("Reverse coefficients").add);
    await waitFor(() =>
      expect(getInputTable("Reverse coefficients").rows).toHaveLength(1),
    );
    commitFieldInput(getInputTable("Reverse coefficients").cell(0), "7.5");

    await deployAndAwaitTask(client, container, draft.key);
    const created = await client.tasks.retrieve({
      key: draft.key,
      schemas: NI.Task.ANALOG_READ_SCHEMAS,
    });
    const [channel] = created.config.channels;
    assert(channel.type === "ai_force_bridge_polynomial");
    // The middle coefficient goes, not the last one.
    expect(channel.forwardCoeffs).toEqual([1, 3]);
    expect(channel.reverseCoeffs).toEqual([7.5]);
  });

  it("should bind a new entry to the channel the device already maps", async () => {
    const dev = await createNIDevice(client);
    const config = {
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 0, { device: dev.key })],
    };
    const first = await renderAnalogRead(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.ANALOG_READ_SCHEMAS,
    });
    first.unmount();
    const existing = await client.channels.retrieve(
      firstTask.config.channels[0].channel,
    );
    const second = await renderAnalogRead(config);
    await findChannelListItem(existing.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.ANALOG_READ_SCHEMAS,
      });
      expect(saved.config.channels[0].channel).toBe(existing.key);
    });
  });

  it("should reuse existing channels when redeployed", async () => {
    const dev = await createNIDevice(client);
    const config = {
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 0, { device: dev.key })],
    };
    const first = await renderAnalogRead(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.ANALOG_READ_SCHEMAS,
    });
    first.unmount();
    const second = await renderAnalogRead(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
    await waitFor(async () => {
      const again = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.ANALOG_READ_SCHEMAS,
      });
      expect(again.config.channels[0].channel).toBe(
        firstTask.config.channels[0].channel,
      );
    });
    const [dvc] = await NI.Device.retrieveTargets(client, [dev.key], "analogInput");
    expect(dvc.channels.channels["0"]).toBe(firstTask.config.channels[0].channel);
  });

  it("should mark the channel list when the task has no channels", async () => {
    const { container } = await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [],
    });
    await clickDeploy(container);
    expect(
      await screen.findByText("At least one enabled channel is required"),
    ).toBeTruthy();
  });

  it("should mark the device field when a channel has no device", async () => {
    const { container } = await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 0, { device: undefined })],
    });
    await clickDeploy(container);
    expect(await screen.findByText("Device is required")).toBeTruthy();
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogRead,
      NI.Task.ANALOG_READ_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });

  it("should create the task with one channel on the given device", async () => {
    const dev = await createNIDevice(client);
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogRead,
      NI.Task.ANALOG_READ_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.config.channels.map(({ device }) => device)).toEqual([dev.key]);
  });

  it("should give each device's first channel the device's widest voltage range", async () => {
    const hardware = (upper: number) => ({
      ...createHardware(),
      aiVoltageRanges: [
        { lower: -0.5, upper: 0.5 },
        { lower: -upper, upper },
      ],
    });
    const first = await createNIDevice(client, {
      hardware: hardware(5),
    });
    const devices = [
      first,
      await createNIDevice(client, {
        rack: first.rack,
        hardware: hardware(60),
      }),
    ];
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogRead,
      NI.Task.ANALOG_READ_SCHEMAS,
      { deviceKeys: devices.map((d) => d.key) },
    );
    expect(
      tsk.config.channels.map((c) =>
        "range" in c ? [c.range.lower, c.range.upper] : null,
      ),
    ).toEqual([
      [-5, 5],
      [-60, 60],
    ]);
  });

  it("should create the task with a channel on each of the given devices", async () => {
    const first = await createNIDevice(client);
    const devices = [first, await createNIDevice(client, { rack: first.rack })];
    const keys = devices.map((d) => d.key);
    const tsk = await createWithHook(
      NI.Task.useCreateAnalogRead,
      NI.Task.ANALOG_READ_SCHEMAS,
      {
        deviceKeys: keys,
      },
    );
    expect(tsk.config.channels.map(({ device }) => device)).toEqual(keys);
  });
});

describe("AnalogRead ports", () => {
  const createDevice = async (rackKey?: rack.Key) =>
    await createNIDevice(client, {
      rack: rackKey,
      hardware: createHardware(),
    });

  const renderWith = async (channels: NI.Task.AIChannel[]) =>
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels,
    });

  const savedPorts = async (key: string) => {
    const saved = await client.tasks.retrieve({
      key,
      schemas: NI.Task.ANALOG_READ_SCHEMAS,
    });
    return saved.config.channels.map((c) => ("port" in c ? c.port : null));
  };

  const cell = (grid: HTMLElement, name: string) =>
    within(grid).getByRole("button", { name });

  const openPorts = async (dev: ni.device.Device) => {
    fireEvent.click(await screen.findByText("Ports"));
    return await screen.findByRole("group", { name: `${dev.name} ports` });
  };

  it("should draw the device location in Inter", async () => {
    const dev = await createDevice();
    await renderWith([createChannel("ai_voltage", 0, { device: dev.key })]);
    await openPorts(dev);
    const { fontFamily } = getComputedStyle(screen.getByText(dev.alias));
    expect(fontFamily).toMatch(/^"?Inter/);
  });

  it.each<[string, (device: string) => NI.Task.AIChannel[], string]>([
    [
      "a port the device does not have",
      (device) => [createChannel("ai_voltage", 20, { device })],
      "The device has no port ai20",
    ],
    [
      "a type the port does not take",
      (device) => [createChannel("ai_thermocouple", 8, { device })],
      "ai8 does not take thermocouple channels",
    ],
    [
      "a terminal configuration the port does not take",
      (device) => [createChannel("ai_voltage", 8, { device, terminalConfig: "Diff" })],
      "ai8 does not take differential",
    ],
  ])("should mark %s", async (_, channels, message) => {
    const dev = await createDevice();
    await renderWith(channels(dev.key));
    expect(await screen.findByText(message)).toBeTruthy();
  });

  const fieldInvalid = (label: string): boolean =>
    screen.getByLabelText(label).getAttribute("aria-invalid") === "true";

  it.each<[string, Partial<NI.Task.AIChannel>, string, string]>([
    [
      "the maximum of a voltage above every range",
      { range: { lower: 0, upper: 20 } },
      "ai_voltage",
      "Maximum value",
    ],
    [
      "the minimum of a voltage below every range",
      { range: { lower: -20, upper: 5 } },
      "ai_voltage",
      "Minimum value",
    ],
    [
      "the maximum of a current outside every range",
      { range: { lower: 0, upper: 0.5 } },
      "ai_current",
      "Maximum value",
    ],
    [
      "the maximum of a linear scale above every range",
      {
        range: { lower: 0, upper: 100 },
        customScale: {
          type: "linear",
          slope: 2,
          yIntercept: 0,
          preScaledUnits: "Volts",
          scaledUnits: "psi",
        },
      },
      "ai_voltage",
      "Maximum value",
    ],
    [
      "the minimum of a map scale below every range",
      {
        range: { lower: -200, upper: 10 },
        customScale: {
          type: "map",
          preScaledMin: 0,
          preScaledMax: 1,
          scaledMin: 0,
          scaledMax: 10,
          preScaledUnits: "Volts",
          scaledUnits: "psi",
        },
      },
      "ai_voltage",
      "Minimum value",
    ],
    [
      "the maximum of a polynomial scale above every range",
      {
        range: { lower: 0, upper: 40 },
        customScale: {
          type: "polynomial",
          forwardCoeffs: [0, 2],
          reverseCoeffs: [0, 0.5],
          preScaledUnits: "Volts",
          scaledUnits: "psi",
        },
      },
      "ai_voltage",
      "Maximum value",
    ],
  ])("should mark %s", async (_, values, type, label) => {
    const dev = await createDevice();
    await renderWith([
      createChannel(type as NI.Task.AIChannelType, 0, {
        device: dev.key,
        name: "chan_ranged",
        ...values,
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await waitFor(() => expect(fieldInvalid(label)).toBe(true));
  });

  it("should hold a reversed range unsaved until the range is valid again", async () => {
    const dev = await createDevice();
    const { draft } = await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: 0, upper: 5 },
      }),
    ]);
    // A second client reads the Core, not the cache the form writes to.
    const reader = createTestClient();
    const savedRange = async () => {
      const saved = await reader.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.ANALOG_READ_SCHEMAS,
      });
      const [c] = saved.config.channels;
      assert("range" in c);
      return [c.range.lower, c.range.upper];
    };
    fireEvent.click(await findChannelListItem("chan_ranged"));

    commitFieldInput(screen.getByLabelText("Minimum value"), "8");
    await waitFor(() => expect(fieldInvalid("Minimum value")).toBe(true));
    fireEvent.pointerEnter(screen.getByLabelText("Minimum value"));
    expect(
      await screen.findByText("Minimum value must be less than maximum value"),
    ).toBeTruthy();
    await sleep.sleep(TimeSpan.milliseconds(500));
    expect(await savedRange()).toEqual([0, 5]);

    commitFieldInput(screen.getByLabelText("Maximum value"), "9");
    await waitFor(async () => expect(await savedRange()).toEqual([8, 9]));
    expect(fieldInvalid("Minimum value")).toBe(false);
  });

  it("should keep a device range error on the minimum when a hold ends", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: 0, upper: 5 },
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    commitFieldInput(screen.getByLabelText("Minimum value"), "8");
    await waitFor(() => expect(fieldInvalid("Minimum value")).toBe(true));
    commitFieldInput(screen.getByLabelText("Minimum value"), "-20");
    fireEvent.pointerEnter(screen.getByLabelText("Minimum value"));
    expect(
      await screen.findByText("The device has no range from -20 to 5 V"),
    ).toBeTruthy();
    expect(fieldInvalid("Minimum value")).toBe(true);
  });

  it("should not deploy while it holds a reversed range", async () => {
    const dev = await createDevice();
    const { container } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, name: "chan_ranged" }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    const execute = vi.spyOn(client.tasks, "executeCommand");
    commitFieldInput(screen.getByLabelText("Minimum value"), "8");
    await waitFor(() => expect(fieldInvalid("Minimum value")).toBe(true));
    await clickDeploy(container);
    await sleep.sleep(TimeSpan.milliseconds(500));
    expect(execute).not.toHaveBeenCalled();
    execute.mockRestore();
  });

  it("should drop a held range when the user leaves the channel", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: 0, upper: 5 },
      }),
      createChannel("ai_voltage", 1, { device: dev.key, name: "chan_other" }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    commitFieldInput(screen.getByLabelText("Minimum value"), "8");
    await waitFor(() => expect(fieldInvalid("Minimum value")).toBe(true));
    fireEvent.click(await findChannelListItem("chan_other"));
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await waitFor(() => expect(fieldInvalid("Minimum value")).toBe(false));
    expect(screen.getByLabelText<HTMLInputElement>("Minimum value").value).toBe("0");
  });

  it("should drop a held range when another client changes the range", async () => {
    const dev = await createDevice();
    const channel = createChannel("ai_voltage", 0, {
      device: dev.key,
      name: "chan_ranged",
      range: { lower: 0, upper: 5 },
    });
    const { draft } = await renderWith([channel]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    commitFieldInput(screen.getByLabelText("Minimum value"), "8");
    await waitFor(() => expect(fieldInvalid("Minimum value")).toBe(true));
    const other = createTestClient();
    await other.tasks.retrieve({ key: draft.key });
    await other.tasks.dispatch(
      draft.key,
      task.set({
        path: ["config", "channels", channel.key],
        value: { ...channel, range: { lower: 1, upper: 6 } },
      }),
    );
    await waitFor(() =>
      expect(screen.getByLabelText<HTMLInputElement>("Minimum value").value).toBe("1"),
    );
    expect(fieldInvalid("Minimum value")).toBe(false);
  });

  it("should set the range from a range of the device", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: -10, upper: 10 },
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await selectFromDropdown("±10 V", "±1 V");
    const min = screen.getByLabelText<HTMLInputElement>("Minimum value");
    await waitFor(() => expect(min.value).toBe("-1"));
    expect(screen.getByLabelText<HTMLInputElement>("Maximum value").value).toBe("1");
  });

  it("should end a held range with a range of the device", async () => {
    const dev = await createDevice();
    const { draft } = await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: -10, upper: 10 },
      }),
    ]);
    // A second client reads the Core, not the cache the form writes to.
    const reader = createTestClient();
    const savedRange = async () => {
      const saved = await reader.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.ANALOG_READ_SCHEMAS,
      });
      const [c] = saved.config.channels;
      assert("range" in c);
      return [c.range.lower, c.range.upper];
    };
    fireEvent.click(await findChannelListItem("chan_ranged"));
    commitFieldInput(screen.getByLabelText("Minimum value"), "20");
    await waitFor(() => expect(fieldInvalid("Minimum value")).toBe(true));
    await selectFromDropdown("Custom", "±1 V");
    await waitFor(async () => expect(await savedRange()).toEqual([-1, 1]));
    expect(fieldInvalid("Minimum value")).toBe(false);
  });

  it("should offer no range of the device to a channel with a custom scale", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_scaled",
        range: { lower: -10, upper: 10 },
        customScale: {
          type: "linear",
          slope: 10,
          yIntercept: 0,
          preScaledUnits: "Volts",
          scaledUnits: "psi",
        },
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_scaled"));
    await screen.findByLabelText("Minimum value");
    expect(screen.queryByText("Custom")).toBeNull();
    expect(screen.queryByText("±10 psi")).toBeNull();
  });

  it("should offer no range of the device to a current through an external shunt", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_current", 0, {
        device: dev.key,
        name: "chan_shunt",
        range: { lower: 0, upper: 0.5 },
        shuntResistorLoc: "External",
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_shunt"));
    await screen.findByLabelText("Minimum value");
    expect(screen.queryByText("Custom")).toBeNull();
  });

  it("should name the values that fit in no range", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: 0, upper: 20 },
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await waitFor(() => expect(fieldInvalid("Maximum value")).toBe(true));

    fireEvent.pointerEnter(screen.getByLabelText("Maximum value"));
    expect(
      await screen.findByText("The device has no range from 0 to 20 V"),
    ).toBeTruthy();
  });

  it("should name the pre-scaled values of a scaled channel that fit in no range", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: 0, upper: 100 },
        customScale: {
          type: "linear",
          slope: 5,
          yIntercept: 0,
          preScaledUnits: "Volts",
          scaledUnits: "psi",
        },
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await waitFor(() => expect(fieldInvalid("Maximum value")).toBe(true));

    fireEvent.pointerEnter(screen.getByLabelText("Maximum value"));
    expect(
      await screen.findByText(
        "The device has no range from 0 to 20 V, which the scale gives for 0 to 100 psi",
      ),
    ).toBeTruthy();
  });

  it.each<[string, () => ni.device.Hardware, Partial<NI.Task.AIChannel>]>([
    ["inside a wider range", createHardware, { range: { lower: -5, upper: 5 } }],
    [
      "on a device that lists no ranges",
      () => ({ ...createHardware(), aiVoltageRanges: [] }),
      { range: { lower: 0, upper: 20 } },
    ],
    [
      "with a custom scale",
      createHardware,
      {
        range: { lower: 0, upper: 100 },
        customScale: {
          type: "linear",
          slope: 10,
          yIntercept: 0,
          preScaledUnits: "Volts",
          scaledUnits: "Volts",
        },
      },
    ],
    [
      "with a table scale",
      createHardware,
      {
        range: { lower: 0, upper: 1000 },
        customScale: {
          type: "table",
          preScaledVals: [0, 1],
          scaledVals: [0, 1],
          preScaledUnits: "Volts",
          scaledUnits: "Volts",
        },
      },
    ],
    [
      "whose scale ends on the edge of a range after rounding",
      createHardware,
      {
        range: { lower: -0.9, upper: 1.1 },
        customScale: {
          type: "linear",
          slope: 0.1,
          yIntercept: 0.1,
          preScaledUnits: "Volts",
          scaledUnits: "psi",
        },
      },
    ],
    [
      "whose scale takes amps",
      createHardware,
      {
        range: { lower: 0, upper: 1000 },
        customScale: {
          type: "linear",
          slope: 1,
          yIntercept: 0,
          preScaledUnits: "Amps",
          scaledUnits: "psi",
        },
      },
    ],
  ])("should not mark a channel %s", async (_, hardware, values) => {
    const dev = await createNIDevice(client, { hardware: hardware() });
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        ...values,
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await screen.findByLabelText("Maximum value");
    expect(fieldInvalid("Minimum value")).toBe(false);
    expect(fieldInvalid("Maximum value")).toBe(false);
  });

  const createCurrentDevice = async () => {
    const hardware = createHardware();
    const [ai0] = hardware.analogInputs;
    hardware.analogInputs[0] = { ...ai0, types: [...ai0.types, "ai_current"] };
    return await createNIDevice(client, { hardware });
  };

  it("should give a channel switched to current the device's current range", async () => {
    const dev = await createCurrentDevice();
    await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, name: "chan_ranged" }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await selectFromDropdown("Voltage", "Current");
    const min = await screen.findByLabelText<HTMLInputElement>("Minimum value");
    await waitFor(() => expect(min.value).toBe("-0.02"));
    expect(screen.getByLabelText<HTMLInputElement>("Maximum value").value).toBe("0.02");
    expect(fieldInvalid("Minimum value")).toBe(false);
    expect(fieldInvalid("Maximum value")).toBe(false);
  });

  it("should give a channel switched to thermocouple a range of 0 to 100", async () => {
    const dev = await createNIDevice(client, {
      hardware: createHardware(),
    });
    await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, name: "chan_ranged" }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await selectFromDropdown("Voltage", "Thermocouple");
    const max = await screen.findByLabelText<HTMLInputElement>("Maximum value");
    await waitFor(() => expect(max.value).toBe("100"));
    expect(screen.getByLabelText<HTMLInputElement>("Minimum value").value).toBe("0");
  });

  it("should keep the range of a scaled channel switched to current", async () => {
    const dev = await createCurrentDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: 0, upper: 100 },
        customScale: {
          type: "linear",
          slope: 10,
          yIntercept: 0,
          preScaledUnits: "Volts",
          scaledUnits: "Volts",
        },
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await selectFromDropdown("Voltage", "Current");
    await screen.findByText("Shunt resistance");
    expect(screen.getByLabelText<HTMLInputElement>("Minimum value").value).toBe("0");
    expect(screen.getByLabelText<HTMLInputElement>("Maximum value").value).toBe("100");
  });

  it("should give a new channel the current range of the channel it copies", async () => {
    const dev = await createCurrentDevice();
    await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, name: "chan_ranged" }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await selectFromDropdown("Voltage", "Current");
    const min = await screen.findByLabelText<HTMLInputElement>("Minimum value");
    await waitFor(() => expect(min.value).toBe("-0.02"));
    fireEvent.click(getAddChannelButton());
    await waitFor(() => {
      const rows = screen.getAllByRole("option");
      expect(rows).toHaveLength(2);
      expect(rows[1].getAttribute("aria-selected")).toBe("true");
    });
    expect(screen.getByLabelText<HTMLInputElement>("Minimum value").value).toBe(
      "-0.02",
    );
    expect(screen.getByLabelText<HTMLInputElement>("Maximum value").value).toBe("0.02");
    expect(fieldInvalid("Minimum value")).toBe(false);
    expect(fieldInvalid("Maximum value")).toBe(false);
  });

  it("should not mark a current outside every range through an external shunt", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_current", 0, {
        device: dev.key,
        name: "chan_ranged",
        range: { lower: 0, upper: 0.5 },
        shuntResistorLoc: "External",
      }),
    ]);
    fireEvent.click(await findChannelListItem("chan_ranged"));
    await screen.findByLabelText("Maximum value");
    expect(fieldInvalid("Minimum value")).toBe(false);
    expect(fieldInvalid("Maximum value")).toBe(false);
  });

  it("should mark a channel on the negative input of a differential channel", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
      createChannel("ai_voltage", 8, {
        device: dev.key,
        terminalConfig: "RSE",
        name: "chan_rse",
      }),
    ]);
    expect(
      await screen.findByText("Another channel uses ai8, its negative input"),
    ).toBeTruthy();
    fireEvent.click(await findChannelListItem("chan_rse"));
    expect(
      await screen.findByText("ai8 is the negative input of another channel"),
    ).toBeTruthy();
  });

  it.each<[string, (device: string) => NI.Task.AIChannel[], number, string, string]>([
    [
      "an error below the minimum",
      (device) => [createChannel("ai_voltage", 0, { device })],
      0.5,
      "samples at least 1 Hz",
      "error",
    ],
    [
      "an error above the single channel maximum",
      (device) => [createChannel("ai_voltage", 0, { device })],
      3_000_000,
      "samples at most 2,000,000 Hz",
      "error",
    ],
    [
      "a warning above the multiplexed maximum",
      (device) => [
        createChannel("ai_voltage", 0, { device }),
        createChannel("ai_voltage", 1, { device }),
      ],
      600_000,
      "may not sample 2 channels faster than 500,000 Hz",
      "warning",
    ],
    [
      "the extra scan channels of a thermocouple device",
      (device) => [createChannel("ai_thermocouple", 0, { device })],
      400_000,
      "may not sample 3 channels faster than 333,333 Hz",
      "warning",
    ],
  ])(
    "should mark the sample rate with %s",
    async (_, channels, rate, message, variant) => {
      const dev = await createDevice();
      await renderAnalogRead({
        ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
        sampleRate: rate,
        channels: channels(dev.key),
      });
      const text = await screen.findByText(`${dev.model} ${message}`);
      expect(text.className).toContain(variant);
    },
  );

  it("should not mark a low sample rate on a device with no minimum", async () => {
    const hardware = createHardware();
    hardware.aiMinRate = undefined;
    const dev = await createNIDevice(client, { hardware });
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      sampleRate: 0.5,
      channels: [createChannel("ai_voltage", 0, { device: dev.key })],
    });
    await screen.findByText("Ports");
    expect(screen.queryByText(/samples at least/)).toBeNull();
  });

  it("should round the displayed minimum rate up to a rate that passes", async () => {
    const hardware = createHardware();
    hardware.aiMinRate = 20e6 / 2 ** 32;
    const dev = await createNIDevice(client, { hardware });
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      sampleRate: 0.00465661,
      channels: [createChannel("ai_voltage", 0, { device: dev.key })],
    });
    expect(await screen.findByText(/samples at least 0.00465662 Hz/)).toBeTruthy();
  });

  it("should not mark the sample rate of a device that reports no rates", async () => {
    const hardware = createHardware();
    hardware.aiMinRate = undefined;
    hardware.aiMaxSingleChannelRate = undefined;
    hardware.aiMaxMultiChannelRate = undefined;
    const dev = await createNIDevice(client, { hardware });
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      sampleRate: 10_000_000,
      channels: [
        createChannel("ai_voltage", 0, { device: dev.key }),
        createChannel("ai_voltage", 1, { device: dev.key }),
      ],
    });
    await screen.findByText("Ports");
    expect(screen.queryByText(/samples at most|may not sample/)).toBeNull();
  });

  it("should deploy channels on free ports of the device", async () => {
    const dev = await createDevice();
    const { container, draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
      createChannel("ai_voltage", 1, { device: dev.key }),
    ]);
    await screen.findByText("Ports");
    await deployAndAwaitTask(client, container, draft.key);
  });

  it("should deploy a channel on any port of a device with no port list", async () => {
    const dev = await createNIDevice(client);
    const { container, draft } = await renderWith([
      createChannel("ai_voltage", 99, { device: dev.key }),
    ]);
    await deployAndAwaitTask(client, container, draft.key);
  });

  it("should deploy a channel on a port that does not report its capabilities", async () => {
    const hardware = createHardware();
    for (const port of [8, 9])
      hardware.analogInputs[port] = {
        ...hardware.analogInputs[port],
        terminalConfigs: [],
        types: [],
      };
    const dev = await createNIDevice(client, { hardware });
    const { container, draft } = await renderWith([
      createChannel("ai_thermocouple", 8, { device: dev.key }),
      createChannel("ai_voltage", 9, { device: dev.key, terminalConfig: "Diff" }),
    ]);
    await deployAndAwaitTask(client, container, draft.key);
  });

  it("should put each negative input under its port, eight pairs to a group", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, terminalConfig: "RSE" }),
    ]);
    const grid = await openPorts(dev);
    expect(grid.children).toHaveLength(1);
    expect(
      within(grid)
        .getAllByRole("button")
        .map((b) => [
          b.getAttribute("aria-label"),
          b.style.gridRow,
          b.style.gridColumn,
        ]),
    ).toEqual(
      Array.from({ length: 8 }, (_, i) => [
        [`ai${i}`, "1", String(i + 1)],
        [`ai${i + 8}`, "2", String(i + 1)],
      ]).flat(),
    );
  });

  it("should show port 0 of a device with no pairs", async () => {
    const hardware = createHardware();
    hardware.analogInputs = hardware.analogInputs.map((p) => ({
      ...p,
      negative: undefined,
    }));
    const dev = await createNIDevice(client, { hardware });
    await renderWith([createChannel("ai_voltage", 1, { device: dev.key })]);
    const grid = await openPorts(dev);
    expect(within(grid).getByRole("button", { name: "ai0" })).toBeTruthy();
  });

  it.each<
    [string, (device: string) => NI.Task.AIChannel[], string, string, boolean, string]
  >([
    [
      "span a differential channel across both ports of its pair",
      (device) => [createChannel("ai_voltage", 2, { device, name: "chan_a" })],
      "ai2",
      "used",
      true,
      "ai2 and ai10: chan_a",
    ],
    [
      "keep the pair apart for a channel that is not differential",
      (device) => [
        createChannel("ai_voltage", 2, {
          device,
          terminalConfig: "RSE",
          name: "chan_a",
        }),
      ],
      "ai10",
      "free",
      false,
      "Add a channel on ai10",
    ],
    [
      "mark a differential pair as a conflict when another channel holds a port",
      (device) => [
        createChannel("ai_voltage", 8, { device, name: "chan_a" }),
        createChannel("ai_voltage", 0, { device, name: "chan_b" }),
      ],
      "ai0",
      "conflict",
      true,
      "ai0 and ai8 are used by chan_b and chan_a",
    ],
    [
      "mark a port two channels hold as a conflict",
      (device) => [
        createChannel("ai_voltage", 9, {
          device,
          terminalConfig: "RSE",
          name: "chan_a",
        }),
        createChannel("ai_voltage", 9, {
          device,
          terminalConfig: "RSE",
          name: "chan_b",
        }),
      ],
      "ai9",
      "conflict",
      false,
      "ai9 is used by chan_a and chan_b",
    ],
  ])("should %s", async (_, channels, name, state, paired, tooltip) => {
    const dev = await createDevice();
    await renderWith(channels(dev.key));
    const target = cell(await openPorts(dev), name);
    expect(target.className).toContain(`console-port-grid__cell--${state}`);
    expect(target.className.includes("console-port-grid__cell--paired")).toBe(paired);
    fireEvent.pointerOver(target, { pointerType: "mouse" });
    expect(await screen.findByText(tooltip)).toBeTruthy();
  });

  it("should add a channel on the next port whose negative input is free", async () => {
    const dev = await createDevice();
    const { container, draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
      createChannel("ai_voltage", 9, { device: dev.key }),
    ]);
    await screen.findByText("Ports");
    fireEvent.click(getIconButton(container, "add"));
    await waitFor(async () => expect(await savedPorts(draft.key)).toEqual([0, 9, 2]));
  });

  it("should add a channel past the device's ports once each pair holds one", async () => {
    const dev = await createDevice();
    const { container, draft } = await renderWith(
      Array.from({ length: 8 }, (_, port) =>
        createChannel("ai_voltage", port, { device: dev.key }),
      ),
    );
    await screen.findByText("Ports");
    fireEvent.click(getIconButton(container, "add"));
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 16]),
    );
  });

  it("should add a channel on the lowest free port of the selected channel's device", async () => {
    const devA = await createNIDevice(client);
    const devB = await createNIDevice(client, { rack: devA.rack });
    const { container, draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: devA.key }),
      createChannel("ai_voltage", 1, { device: devA.key }),
      createChannel("ai_voltage", 0, { device: devB.key, name: "chan_b" }),
    ]);
    fireEvent.click(await findChannelListItem("chan_b"));
    fireEvent.click(getIconButton(container, "add"));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.ANALOG_READ_SCHEMAS,
      });
      expect(
        saved.config.channels.map((c) => [c.device, "port" in c ? c.port : null]),
      ).toEqual([
        [devA.key, 0],
        [devA.key, 1],
        [devB.key, 0],
        [devB.key, 1],
      ]);
    });
  });

  it("should set the channel's port from a click on the grid", async () => {
    const dev = await createDevice();
    const { draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
    ]);
    const grid = await screen.findByRole("group", { name: "Port" });
    expect(cell(grid, "ai0").getAttribute("aria-pressed")).toBe("true");
    fireEvent.click(cell(grid, "ai3"));
    await waitFor(() =>
      expect(cell(grid, "ai3").getAttribute("aria-pressed")).toBe("true"),
    );
    await waitFor(async () => expect(await savedPorts(draft.key)).toEqual([3]));
  });

  it("should take a port number for a device with no port list", async () => {
    const dev = await createNIDevice(client);
    await renderWith([createChannel("ai_voltage", 7, { device: dev.key })]);
    await screen.findByText("Terminal configuration");
    expect(screen.queryByRole("group", { name: "Port" })).toBeNull();
    expect(screen.getByDisplayValue("7")).toBeTruthy();
  });

  it("should mark a channel that shares its port while the user edits", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
      createChannel("ai_voltage", 0, { device: dev.key }),
    ]);
    expect(await screen.findByText("Another channel uses ai0")).toBeTruthy();
  });

  it("should mark a channel that shares its port on a device that does not load", async () => {
    await renderWith([createChannel("ai_voltage", 0), createChannel("ai_voltage", 0)]);
    expect(await screen.findByText("Another channel uses ai0")).toBeTruthy();
  });

  it("should not mark one port that channels on two devices use", async () => {
    const devA = await createDevice();
    const devB = await createDevice(devA.rack);
    await renderWith([
      createChannel("ai_voltage", 0, { device: devA.key }),
      createChannel("ai_voltage", 0, { device: devB.key }),
    ]);
    await openPorts(devA);
    fireEvent.click(screen.getByText("List"));
    expect(screen.queryByText("Another channel uses ai0")).toBeNull();
  });

  it("should not mark two channels that take no port", async () => {
    const dev = await createDevice();
    const builtin = (): NI.Task.AIChannel => ({
      ...NI.Task.createAIChannel("ai_temp_builtin"),
      key: id.create(),
      device: dev.key,
    });
    await renderWith([builtin(), builtin()]);
    await openPorts(dev);
    fireEvent.click(screen.getByText("List"));
    expect(screen.queryByText(/Another channel uses/)).toBeNull();
  });

  it("should list only the channel types the port takes", async () => {
    const dev = await createDevice();
    await renderWith([createChannel("ai_voltage", 8, { device: dev.key })]);
    fireEvent.click(await findDialogTriggerByText("Voltage"));
    await screen.findByText("Temperature built-in sensor");
    expect(screen.queryByText("Thermocouple")).toBeNull();
  });

  it("should list every type and terminal configuration on a port that does not report them", async () => {
    const hardware = createHardware();
    hardware.analogInputs[8] = {
      ...hardware.analogInputs[8],
      terminalConfigs: [],
      types: [],
    };
    const dev = await createNIDevice(client, { hardware });
    await renderWith([createChannel("ai_voltage", 8, { device: dev.key })]);
    fireEvent.click(await findDialogTriggerByText("Voltage"));
    expect(await screen.findByText("Thermocouple")).toBeTruthy();
    fireEvent.click(await findDialogTriggerByText("Default (Referenced single ended)"));
    expect(await screen.findByText("Differential")).toBeTruthy();
  });

  it("should show the terminal configuration Default gives on the port", async () => {
    const dev = await createDevice();
    await renderWith([createChannel("ai_voltage", 8, { device: dev.key })]);
    expect(
      await findDialogTriggerByText("Default (Referenced single ended)"),
    ).toBeTruthy();
  });

  it("should show Default alone on a port whose default was not read", async () => {
    const hardware = createHardware();
    hardware.analogInputs[8] = {
      ...hardware.analogInputs[8],
      defaultTerminalConfig: undefined,
    };
    const dev = await createNIDevice(client, { hardware });
    await renderWith([createChannel("ai_voltage", 8, { device: dev.key })]);
    expect(await findDialogTriggerByText("Default")).toBeTruthy();
  });

  it("should resolve Default for a current channel on a port that takes only current", async () => {
    const hardware = createHardware();
    hardware.analogInputs[0] = {
      ...hardware.analogInputs[0],
      terminalConfigs: ["RSE", "Diff"],
      defaultTerminalConfig: "Diff",
      types: ["ai_current"],
    };
    const dev = await createNIDevice(client, { hardware });
    await renderWith([
      createChannel("ai_current", 0, { device: dev.key }),
      createChannel("ai_voltage", 8, { device: dev.key }),
    ]);
    expect(await findDialogTriggerByText("Default (Differential)")).toBeTruthy();
    expect(
      await screen.findByText("Another channel uses ai8, its negative input"),
    ).toBeTruthy();
    expect(document.querySelector(".console-port-badge")?.className).toContain(
      "console-port-badge--conflict",
    );
  });

  it("should add a channel on a free port from the ports view", async () => {
    const dev = await createDevice();
    const { draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
    ]);
    fireEvent.click(await screen.findByText("Ports"));
    const grid = await screen.findByRole("group", { name: `${dev.name} ports` });
    fireEvent.click(cell(grid, "ai3"));
    await waitFor(async () => expect(await savedPorts(draft.key)).toEqual([0, 3]));
    expect(cell(grid, "ai3").getAttribute("aria-pressed")).toBe("true");
  });

  it("should add a channel on a typed NI device of the rack from the ports view", async () => {
    const dev = await createDevice();
    const other = await createTypedNIDevice(client, dev.rack);
    const { draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
    ]);
    fireEvent.click(await screen.findByText("Ports"));
    await selectFromDropdown("Add device", other.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.ANALOG_READ_SCHEMAS,
      });
      expect(saved.config.channels.map(({ device }) => device)).toEqual([
        dev.key,
        other.key,
      ]);
    });
  });

  it("should add a channel on the clicked port when the first channel has no port", async () => {
    const dev = await createDevice();
    const { draft } = await renderWith([
      {
        ...NI.Task.createAIChannel("ai_temp_builtin"),
        key: id.create(),
        device: dev.key,
      },
    ]);
    fireEvent.click(await screen.findByText("Ports"));
    const grid = await screen.findByRole("group", { name: `${dev.name} ports` });
    fireEvent.click(cell(grid, "ai3"));
    await waitFor(async () => expect(await savedPorts(draft.key)).toEqual([null, 3]));
    expect(cell(grid, "ai3").getAttribute("aria-pressed")).toBe("true");
  });

  it("should select the channel on a used port from the ports view", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, name: "chan_first" }),
      createChannel("ai_voltage", 1, { device: dev.key, name: "chan_second" }),
    ]);
    fireEvent.click(await screen.findByText("Ports"));
    const grid = await screen.findByRole("group", { name: `${dev.name} ports` });
    expect(cell(grid, "ai0").getAttribute("aria-pressed")).toBe("true");
    fireEvent.click(cell(grid, "ai1"));
    await waitFor(() =>
      expect(cell(grid, "ai1").getAttribute("aria-pressed")).toBe("true"),
    );
    expect(cell(grid, "ai0").getAttribute("aria-pressed")).toBe("false");
    expect(screen.getByText("chan_second")).toBeTruthy();
  });

  it("should offer no ports view when no device has a port list", async () => {
    const dev = await createNIDevice(client);
    await renderWith([createChannel("ai_voltage", 0, { device: dev.key })]);
    await screen.findByText("Terminal configuration");
    expect(screen.queryByText("Ports")).toBeNull();
  });
});

describe("AnalogRead disabled channels", () => {
  const createDevice = async () =>
    await createNIDevice(client, { hardware: createHardware() });

  const renderWith = async (channels: NI.Task.AIChannel[]) =>
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels,
    });

  const openPorts = async (dev: ni.device.Device) => {
    fireEvent.click(await screen.findByText("Ports"));
    return await screen.findByRole("group", { name: `${dev.name} ports` });
  };

  it("should show a port a disabled channel holds as used and disabled", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 3, {
        device: dev.key,
        disabled: true,
        name: "chan_off",
      }),
    ]);
    const badge = await waitFor(() => {
      const b = document.querySelector(".console-port-badge");
      assert(b != null);
      return b;
    });
    expect(badge.className).toContain("console-port-badge--disabled");
    const port = within(await openPorts(dev)).getByRole("button", { name: "ai3" });
    expect(port.className).toContain("console-port-grid__cell--used");
    expect(port.className).toContain("console-port-grid__cell--disabled");
    fireEvent.contextMenu(port);
    expect(await screen.findByText("Enable")).toBeTruthy();
  });

  it("should show no conflict for a port a disabled channel shares until it is enabled", async () => {
    const dev = await createDevice();
    await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        disabled: true,
        name: "chan_off",
      }),
      createChannel("ai_voltage", 0, { device: dev.key, name: "chan_on" }),
    ]);
    const grid = await openPorts(dev);
    const port = within(grid).getByRole("button", { name: "ai0" });
    expect(port.className).toContain("console-port-grid__cell--used");
    expect(port.className).not.toContain("console-port-grid__cell--conflict");
    expect(port.className).not.toContain("console-port-grid__cell--disabled");
    fireEvent.click(screen.getByText("List"));
    expect(screen.queryByText("Another channel uses ai0")).toBeNull();
    fireEvent.click(
      within(await findChannelListItem("chan_off")).getByLabelText("Enabled"),
    );
    expect(await screen.findByText("Another channel uses ai0")).toBeTruthy();
  });

  it("should deploy and redeploy a disabled channel on a port another channel uses", async () => {
    const dev = await createNIDevice(client);
    const first = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, disabled: true }),
      createChannel("ai_voltage", 0, { device: dev.key }),
    ]);
    const { config } = await deployAndAwaitTask(
      client,
      first.container,
      first.draft.key,
      NI.Task.ANALOG_READ_SCHEMAS,
    );
    expect(config.channels[1].channel).toBe(config.channels[0].channel);
    first.unmount();
    const second = await renderAnalogRead(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
  });

  it("should name a new shared data channel after its enabled channel", async () => {
    const dev = await createNIDevice(client);
    const enabled = uniqueName("chan_on");
    const { container, draft } = await renderWith([
      createChannel("ai_voltage", 0, {
        device: dev.key,
        disabled: true,
        name: uniqueName("chan_off"),
      }),
      createChannel("ai_voltage", 0, { device: dev.key, name: enabled }),
    ]);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.ANALOG_READ_SCHEMAS,
    );
    const created = await client.channels.retrieve(config.channels[0].channel);
    expect(created.name).toBe(enabled);
  });

  it("should deploy a disabled channel on a port the device does not have", async () => {
    const dev = await createDevice();
    const { container, draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key }),
      createChannel("ai_voltage", 20, { device: dev.key, disabled: true }),
    ]);
    await screen.findByText("Ports");
    await deployAndAwaitTask(client, container, draft.key);
  });

  it("should add a channel on the next port past one a disabled channel holds", async () => {
    const dev = await createDevice();
    const { container, draft } = await renderWith([
      createChannel("ai_voltage", 0, { device: dev.key, disabled: true }),
    ]);
    await screen.findByText("Ports");
    fireEvent.click(getIconButton(container, "add"));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.ANALOG_READ_SCHEMAS,
      });
      expect(saved.config.channels.map((c) => ("port" in c ? c.port : null))).toEqual([
        0, 1,
      ]);
    });
  });
});

describe("AnalogRead channel names", () => {
  it("should show the name deploying gives each channel in the list", async () => {
    const dev = await createNIDevice(client);
    await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: [createChannel("ai_voltage", 2, { device: dev.key })],
    });
    const item = await findChannelListItem(`${dev.identifier}_ai_2`);
    expect(within(item).queryByText("No channel")).toBeNull();
  });
});

describe("AnalogRead index", () => {
  const deploy = async (device: string, ports: number[]) => {
    const { container, draft, unmount } = await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: ports.map((port) => createChannel("ai_voltage", port, { device })),
    });
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.ANALOG_READ_SCHEMAS,
    );
    unmount();
    return { key: draft.key, channels: config.channels };
  };

  const failDeploy = async (device: string, ports: number[], index: string) => {
    const { container, unmount } = await renderAnalogRead({
      ...NI.Task.ANALOG_READ_SCHEMAS.config.parse({}),
      channels: ports.map((port) => createChannel("ai_voltage", port, { device })),
    });
    await clickFailedDeploy(container);
    await screen.findByText(
      new RegExp(`A channel named ${index} already exists. Rename or delete it`),
    );
    unmount();
  };

  it("should give a new port the index after the index is renamed", async () => {
    const dev = await createNIDevice(client);
    const first = await deploy(dev.key, [0]);
    const ai0 = await client.channels.retrieve(first.channels[0].channel);
    await client.channels.rename(ai0.index, `${dev.identifier}_ai_clock`);
    const second = await deploy(dev.key, [0, 1]);
    const ai1 = await client.channels.retrieve(second.channels[1].channel);
    expect(ai1.index).toBe(ai0.index);
    expect(
      await client.channels.retrieve({ name: [`${dev.identifier}_ai_time`] }),
    ).toEqual([]);
  });

  it("should name the index when every channel on it is deleted", async () => {
    const dev = await createNIDevice(client);
    const name = `${dev.identifier}_ai_time`;
    const first = await deploy(dev.key, [0]);
    const ai0 = await client.channels.retrieve(first.channels[0].channel);
    await client.tasks.delete(first.key);
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({ path: ["analog_input"], value: { channels: {} } }),
    );
    await client.write(TimeStamp.now(), { [ai0.index]: [TimeStamp.now()] });
    await client.channels.delete(ai0.key);
    await failDeploy(dev.key, [0], name);
    expect((await client.channels.retrieve(ai0.index)).name).toBe(name);
  });

  it("should refuse a second device with the same identifier", async () => {
    const dev = await createNIDevice(client);
    const other = await createNIDevice(client, { identifier: dev.identifier });
    const name = `${dev.identifier}_ai_time`;
    const first = await deploy(dev.key, [0]);
    const ai0 = await client.channels.retrieve(first.channels[0].channel);
    await failDeploy(other.key, [0], name);
    expect((await client.channels.retrieve(ai0.index)).name).toBe(name);
    const stored = await client.ni.devices.retrieve({ key: other.key });
    expect(stored.analogInput.channels).toEqual({});
  });
});
