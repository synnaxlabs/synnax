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
import { caseconv, type closedBounds, id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import {
  createHardware,
  createNIDevice,
  renderNITaskForm,
} from "@/feature/ni/task/testutil";
import {
  awaitScaleOf,
  clickNewScale,
  createScale,
  expectRawChannel,
  saveRawReading,
} from "@/platform/scale/testutil";
import {
  clickDeploy,
  commitFieldInput,
  createWithHook,
  deployAndAwaitTask,
  findChannelListItem,
  preloadForms,
  selectFromDropdown,
} from "@/platform/task/testutil";
import {
  findDialogTriggerByText,
  getIconButton,
  getInputByItemLabel,
} from "@/testutil";

const client = createTestClient();

await preloadForms(NI.Task.FORMS);

type CreateChannelOverrides = Partial<NI.Task.CIChannel>;

const createChannel = (
  type: NI.Task.CIChannelType,
  port: number,
  overrides: CreateChannelOverrides = {},
): NI.Task.CIChannel =>
  ({
    ...NI.Task.createCIChannel(type),
    key: id.create(),
    port,
    ...overrides,
  }) as NI.Task.CIChannel;

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<NI.Task.CounterReadSchemas> = {
  name: "NI counter read task",
  type: NI.Task.COUNTER_READ_TYPE,
  config: NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
};

const createDraft = async (
  config: task.Payload<NI.Task.CounterReadSchemas>["config"],
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, NI.Task.COUNTER_READ_SCHEMAS, {
    renameIfTaken: true,
  });

const renderCounterRead = async (
  config: task.Payload<NI.Task.CounterReadSchemas>["config"],
) => {
  const draft = await createDraft(config);
  const rendered = await renderNITaskForm(NI.Task.FORMS[NI.Task.COUNTER_READ_TYPE], {
    client,
    taskKey: draft.key,
  });
  return { ...rendered, draft };
};

const createConfig = (channels: NI.Task.CIChannel[]) => ({
  ...NI.Task.COUNTER_READ_SCHEMAS.config.parse({}),
  channels,
});

describe("CounterRead", () => {
  it("should render the detail form for every channel type as it is selected", async () => {
    const cases: [NI.Task.CIChannelType, string][] = [
      ["ci_frequency", "Measurement method"],
      ["ci_edge_count", "Count direction"],
      ["ci_period", "Measurement method"],
      ["ci_pulse_width", "Starting edge"],
      ["ci_semi_period", "Units"],
      ["ci_two_edge_sep", "Edge 1"],
      ["ci_velocity_linear", "Distance / pulse"],
      ["ci_velocity_angular", "Pulses / rev"],
      ["ci_position_linear", "Z index enable"],
      ["ci_position_angular", "Initial angle"],
      ["ci_duty_cycle", "Active edge"],
    ];
    await renderCounterRead(
      createConfig(
        cases.map(([type], i) => createChannel(type, i, { name: `chan_${type}` })),
      ),
    );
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

  it.each<
    [
      NI.Task.CIChannelType,
      Partial<NI.Task.CIChannel>,
      string,
      closedBounds.ClosedBounds,
    ]
  >([
    [
      "ci_frequency",
      { units: "Ticks", range: { lower: 2, upper: 50 } },
      "ticks",
      { lower: 2, upper: 50 },
    ],
    [
      "ci_velocity_angular",
      { units: "Degrees/s", range: { lower: 0, upper: 90 } },
      "°/s",
      { lower: 0, upper: 90 },
    ],
    // The range of a duty cycle is the frequency of the signal.
    ["ci_duty_cycle", {}, "", { lower: 0, upper: 1 }],
    ["ci_edge_count", {}, "", { lower: 0, upper: 10 }],
  ])(
    "should start a new scale of a %s channel",
    async (type, overrides, unit, preScaled) => {
      const { draft } = await renderCounterRead(
        createConfig([createChannel(type, 0, { ...overrides, name: "chan" })]),
      );
      fireEvent.click(await findChannelListItem("chan"));
      await clickNewScale();
      const s = await awaitScaleOf(client, draft.key);
      expect(s.name).toMatch(/^chan/);
      expect(s.inputUnit).toBe(unit);
      expect(s.curve).toMatchObject({ type: "map", preScaled });
    },
  );

  it("should reveal the measurement time field for two-counter high-frequency measurement", async () => {
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 0, { measMethod: "HighFreq2Ctr" })]),
    );
    await waitFor(() => expect(screen.getByText("Measurement time")).toBeTruthy());
    expect(screen.queryByText("Divisor")).toBeNull();
  });

  it("should show a measurement time stored in nanoseconds", async () => {
    const { container } = await renderCounterRead(
      createConfig([
        createChannel("ci_frequency", 0, { measMethod: "HighFreq2Ctr", measTime: 2e6 }),
      ]),
    );
    await waitFor(() =>
      expect(getInputByItemLabel(container, "Measurement time").value).toBe("2ms"),
    );
  });

  it("should read a measurement time typed alone as seconds", async () => {
    const { container } = await renderCounterRead(
      createConfig([createChannel("ci_frequency", 0, { measMethod: "HighFreq2Ctr" })]),
    );
    const input = await waitFor(() =>
      getInputByItemLabel(container, "Measurement time"),
    );
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "0.003" } });
    fireEvent.blur(input);
    await waitFor(() => expect(input.value).toBe("3ms"));
  });

  it("should reveal the divisor field for two-counter large-range measurement", async () => {
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 0, { measMethod: "LargeRng2Ctr" })]),
    );
    await waitFor(() => expect(screen.getByText("Divisor")).toBeTruthy());
    expect(screen.queryByText("Measurement time")).toBeNull();
  });

  it("should clamp the divisor to at least 1", async () => {
    await renderCounterRead(
      createConfig([
        createChannel("ci_frequency", 0, { measMethod: "LargeRng2Ctr", divisor: 7 }),
      ]),
    );
    const input = await screen.findByDisplayValue("7");
    fireEvent.change(input, { target: { value: "0" } });
    fireEvent.blur(input);
    await waitFor(() => expect((input as HTMLInputElement).value).toBe("1"));
  });

  it("should clamp the initial count to at least 0", async () => {
    await renderCounterRead(
      createConfig([createChannel("ci_edge_count", 0, { initialCount: 9 })]),
    );
    const input = await screen.findByDisplayValue("9");
    fireEvent.change(input, { target: { value: "-4" } });
    fireEvent.blur(input);
    await waitFor(() => expect((input as HTMLInputElement).value).toBe("0"));
  });

  it("should swap the channel to the newly selected type", async () => {
    await renderCounterRead(createConfig([createChannel("ci_frequency", 0)]));
    await screen.findByText("Measurement method");
    await selectFromDropdown("Frequency", "Edge count");
    await waitFor(() => expect(screen.getByText("Count direction")).toBeTruthy());
    expect(screen.queryByText("Measurement method")).toBeNull();
  });

  it("should save the raw readings of a channel beside its values", async () => {
    const dev = await createNIDevice(client);
    const name = uniqueName("flow");
    const { container, draft } = await renderCounterRead(
      createConfig([createChannel("ci_frequency", 0, { device: dev.key, name })]),
    );
    fireEvent.click(await findChannelListItem(name));
    await saveRawReading();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      NI.Task.COUNTER_READ_SCHEMAS,
    );
    await expectRawChannel(client, config.channels[0]);
  });

  it("should create counter channels and update the device", async () => {
    const dev = await createNIDevice(client);
    const namedChannel = uniqueName("ctr_named");
    const rendered = await renderCounterRead(
      createConfig([
        createChannel("ci_frequency", 0, { device: dev.key }),
        createChannel("ci_edge_count", 1, { device: dev.key, name: namedChannel }),
      ]),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
    const created = await client.tasks.retrieve({
      key: rendered.draft.key,
      schemas: NI.Task.COUNTER_READ_SCHEMAS,
    });
    expect(created.type).toBe(NI.Task.COUNTER_READ_TYPE);
    expect(created.rack).toBe(dev.rack);
    const [c0, c1] = created.config.channels;
    expect(c0.channel).not.toBe(0);
    expect(c1.channel).not.toBe(0);

    const identifier = dev.identifier;
    const defaultNamed = await client.channels.retrieve(c0.channel);
    expect(defaultNamed.name).toBe(`${identifier}_ctr_0`);
    const named = await client.channels.retrieve(c1.channel);
    expect(named.name).toBe(namedChannel);

    const [updated] = await NI.Device.retrieveTargets(
      client,
      [dev.key],
      "counterInput",
    );
    expect(updated.channels.channels["0"]).toBe(c0.channel);
    expect(updated.channels.channels["1"]).toBe(c1.channel);
  });

  it("should bind a new entry to the channel the device already maps", async () => {
    const dev = await createNIDevice(client);
    const config = createConfig([
      createChannel("ci_frequency", 0, { device: dev.key }),
    ]);
    const first = await renderCounterRead(config);
    await deployAndAwaitTask(client, first.container, first.draft.key);
    const firstTask = await client.tasks.retrieve({
      key: first.draft.key,
      schemas: NI.Task.COUNTER_READ_SCHEMAS,
    });
    first.unmount();
    const existing = await client.channels.retrieve(
      firstTask.config.channels[0].channel,
    );
    const second = await renderCounterRead(config);
    await findChannelListItem(existing.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: NI.Task.COUNTER_READ_SCHEMAS,
      });
      expect(saved.config.channels[0].channel).toBe(existing.key);
    });
  });

  it("should mark the channel list when the task has no channels", async () => {
    const { container } = await renderCounterRead(createConfig([]));
    await clickDeploy(container);
    expect(
      await screen.findByText("At least one enabled channel is required"),
    ).toBeTruthy();
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      NI.Task.useCreateCounterRead,
      NI.Task.COUNTER_READ_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });

  it("should create the task with one channel on the given device", async () => {
    const dev = await createNIDevice(client);
    const tsk = await createWithHook(
      NI.Task.useCreateCounterRead,
      NI.Task.COUNTER_READ_SCHEMAS,
      { deviceKey: dev.key },
    );
    expect(tsk.config.channels.map(({ device }) => device)).toEqual([dev.key]);
  });

  it("should create the task with a channel on each of the given devices", async () => {
    const first = await createNIDevice(client);
    const devices = [first, await createNIDevice(client, { rack: first.rack })];
    const keys = devices.map((d) => d.key);
    const tsk = await createWithHook(
      NI.Task.useCreateCounterRead,
      NI.Task.COUNTER_READ_SCHEMAS,
      {
        deviceKeys: keys,
      },
    );
    expect(tsk.config.channels.map(({ device }) => device)).toEqual(keys);
  });
});

describe("CounterRead ports", () => {
  it("should list the PFI terminals of the device", async () => {
    const dev = await createNIDevice(client, {
      hardware: createHardware(),
    });
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 0, { device: dev.key })]),
    );
    fireEvent.click(await findDialogTriggerByText("Select input terminal"));
    await screen.findByText("PFI3");
    expect(screen.queryByText("PFI4")).toBeNull();
  });

  it("should deploy a channel on a counter that does not report its types", async () => {
    const hardware = createHardware();
    hardware.counterInputs[0] = { ...hardware.counterInputs[0], types: [] };
    const dev = await createNIDevice(client, { hardware });
    const rendered = await renderCounterRead(
      createConfig([createChannel("ci_frequency", 0, { device: dev.key })]),
    );
    await deployAndAwaitTask(client, rendered.container, rendered.draft.key);
  });

  it("should mark a counter the device does not have", async () => {
    const dev = await createNIDevice(client, {
      hardware: createHardware(),
    });
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 4, { device: dev.key })]),
    );
    expect(await screen.findByText("The device has no counter ctr4")).toBeTruthy();
  });

  it("should add a channel on the lowest free counter of the selected channel's device", async () => {
    const devA = await createNIDevice(client, {
      hardware: createHardware(),
    });
    const devB = await createNIDevice(client, { rack: devA.rack });
    const { container, draft } = await renderCounterRead(
      createConfig([
        createChannel("ci_frequency", 0, { device: devA.key }),
        createChannel("ci_frequency", 0, { device: devB.key }),
        createChannel("ci_frequency", 1, { device: devB.key }),
      ]),
    );
    await screen.findByText("Ports");
    fireEvent.click(getIconButton(container, "add"));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: NI.Task.COUNTER_READ_SCHEMAS,
      });
      expect(saved.config.channels.map(({ device, port }) => [device, port])).toEqual([
        [devA.key, 0],
        [devB.key, 0],
        [devB.key, 1],
        [devA.key, 1],
      ]);
    });
  });

  it("should mark a counter two channels share", async () => {
    const dev = await createNIDevice(client, {
      hardware: createHardware(),
    });
    await renderCounterRead(
      createConfig([
        createChannel("ci_frequency", 0, { device: dev.key }),
        createChannel("ci_frequency", 0, { device: dev.key }),
      ]),
    );
    expect(await screen.findByText("Another channel uses ctr0")).toBeTruthy();
  });

  it("should not mark one counter that channels on two devices use", async () => {
    const devA = await createNIDevice(client, {
      hardware: createHardware(),
    });
    const devB = await createNIDevice(client, {
      rack: devA.rack,
      hardware: createHardware(),
    });
    await renderCounterRead(
      createConfig([
        createChannel("ci_frequency", 0, { device: devA.key }),
        createChannel("ci_frequency", 0, { device: devB.key }),
      ]),
    );
    await screen.findByText("Ports");
    expect(screen.queryByText("Another channel uses ctr0")).toBeNull();
  });

  it("should list PFI0 to PFI15 for a device with no port list", async () => {
    const dev = await createNIDevice(client);
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 0, { device: dev.key })]),
    );
    fireEvent.click(await findDialogTriggerByText("Select input terminal"));
    expect(await screen.findByText("PFI15")).toBeTruthy();
  });
});

describe("CounterRead channel names", () => {
  it("should show the name deploying gives each channel in the list", async () => {
    const dev = await createNIDevice(client);
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 1, { device: dev.key })]),
    );
    const item = await findChannelListItem(`${dev.identifier}_ctr_1`);
    expect(within(item).queryByText("No channel")).toBeNull();
  });

  it("should rename the channels in the list when the device's identifier changes", async () => {
    const dev = await createNIDevice(client);
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 1, { device: dev.key })]),
    );
    await findChannelListItem(`${dev.identifier}_ctr_1`);
    const identifier = id.create();
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({ path: ["identifier"], value: identifier }),
    );
    expect(await findChannelListItem(`${identifier}_ctr_1`)).toBeTruthy();
  });
});

describe("CounterRead hardware", () => {
  it("should check the channels against hardware the device reports after the form opens", async () => {
    const dev = await createNIDevice(client);
    await renderCounterRead(
      createConfig([createChannel("ci_frequency", 4, { device: dev.key })]),
    );
    await findChannelListItem(`${dev.identifier}_ctr_4`);
    expect(screen.queryByText("The device has no counter ctr4")).toBeNull();
    await client.ni.devices.dispatch(
      dev.key,
      ni.device.set({
        path: ["hardware"],
        value: caseconv.camelToSnake(createHardware()),
      }),
    );
    expect(await screen.findByText("The device has no counter ctr4")).toBeTruthy();
  });
});

describe("CounterRead disabled channels", () => {
  it("should deploy and redeploy a disabled channel on a counter another channel uses", async () => {
    const dev = await createNIDevice(client);
    const first = await renderCounterRead(
      createConfig([
        createChannel("ci_frequency", 0, { device: dev.key, disabled: true }),
        createChannel("ci_frequency", 0, { device: dev.key }),
      ]),
    );
    const { config } = await deployAndAwaitTask(
      client,
      first.container,
      first.draft.key,
      NI.Task.COUNTER_READ_SCHEMAS,
    );
    expect(config.channels[1].channel).toBe(config.channels[0].channel);
    first.unmount();
    const second = await renderCounterRead(config);
    await deployAndAwaitTask(client, second.container, second.draft.key);
  });
});

describe("CounterRead range units", () => {
  const expectRangeUnits = (units: string) =>
    waitFor(() => {
      for (const label of ["Minimum value", "Maximum value"]) {
        const input = screen.getByLabelText(label);
        expect(
          within(input.parentElement as HTMLElement).getByText(units),
        ).toBeTruthy();
      }
    });

  it.each([
    ["ci_period", "s", {}],
    ["ci_frequency", "ticks", { units: "Ticks" }],
    ["ci_velocity_angular", "°/s", { units: "Degrees/s" }],
    ["ci_duty_cycle", "Hz", {}],
  ] as const)("should show a %s range in %s", async (type, units, overrides) => {
    await renderCounterRead(
      createConfig([createChannel(type, 0, { ...overrides, name: "chan" })]),
    );
    fireEvent.click(await findChannelListItem("chan"));
    await expectRangeUnits(units);
  });

  it("should follow the selected units", async () => {
    await renderCounterRead(
      createConfig([createChannel("ci_period", 0, { name: "chan" })]),
    );
    fireEvent.click(await findChannelListItem("chan"));
    await expectRangeUnits("s");
    await selectFromDropdown("Seconds", "Ticks");
    await expectRangeUnits("ticks");
  });

  it("should convert a period range typed in another unit", async () => {
    await renderCounterRead(
      createConfig([createChannel("ci_period", 0, { name: "chan" })]),
    );
    fireEvent.click(await findChannelListItem("chan"));
    const max = await screen.findByLabelText<HTMLInputElement>("Maximum value");
    commitFieldInput(max, "50 ms");
    await waitFor(() => expect(max.value).toBe("0.05"));
  });

  it.each(["ci_frequency", "ci_duty_cycle"] as const)(
    "should show a scaled %s range in Hz",
    async (type) => {
      const scale = await createScale(client, { inputUnit: "", outputUnit: "rpm" });
      await renderCounterRead(
        createConfig([createChannel(type, 0, { scale: scale.key, name: "chan" })]),
      );
      fireEvent.click(await findChannelListItem("chan"));
      await expectRangeUnits("Hz");
    },
  );
});
