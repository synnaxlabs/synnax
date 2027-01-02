// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type channel, type Synnax, task } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";
import type { z } from "zod";

import { LabJack } from "@/feature/labjack";
import {
  createAnalogReadChannel,
  createDigitalReadChannel,
  createLabJackDevice,
  createThermocoupleReadChannel,
} from "@/feature/labjack/testutil";
import { createIntegerCopier } from "@/platform/arc/testutil";
import { findButton } from "@/platform/modals/testutil";
import {
  awaitScaleOf,
  clickNewScale,
  createScale,
  expectRawChannel,
  saveRawReading,
} from "@/platform/scale/testutil";
import {
  awaitCommand,
  awaitEditableForm,
  awaitTare,
  clickDeploy,
  clickFailedDeploy,
  createTaskStatus,
  createWithHook,
  deployAndAwaitTask,
  expectRedeployTooltip,
  findChannelListItem,
  findDetailsPane,
  preloadForms,
  renderTaskFormTab,
  type RenderTaskFormTabOptions,
  reportTaskRunning,
  selectFromDropdown,
} from "@/platform/task/testutil";
import { expectFieldStatus, findDialogTriggerByText, findIconButton } from "@/testutil";

const client = createTestClient();

await preloadForms(LabJack.Task.FORMS);

// The form renders read-only until the update grant lands, and a preview field renders
// no input, so wait for it to become editable before querying fields.
const renderRead = async (options: RenderTaskFormTabOptions = {}) => {
  const rendered = await renderTaskFormTab(
    LabJack.Task.FORMS[LabJack.Task.READ_TYPE],
    options,
  );
  await awaitEditableForm();
  return rendered;
};

const createConfig = (
  device: string | undefined,
  channels: LabJack.Task.ReadChannel[],
): z.infer<LabJack.Task.ReadSchemas["config"]> => ({
  ...LabJack.Task.READ_SCHEMAS.config.parse({}),
  device,
  channels,
});

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<LabJack.Task.ReadSchemas> = {
  name: "LabJack read task",
  type: LabJack.Task.READ_TYPE,
  config: LabJack.Task.READ_SCHEMAS.config.parse({}),
};

const createDraft = async (
  client: Synnax,
  config: z.infer<LabJack.Task.ReadSchemas["config"]>,
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, LabJack.Task.READ_SCHEMAS, {
    renameIfTaken: true,
  });

const readConfig = async (key: task.Key) =>
  (await client.tasks.retrieve({ key, schemas: LabJack.Task.READ_SCHEMAS })).config;

describe("Read", () => {
  describe("a deploy that stops an automation from starting again", () => {
    const setup = async () => {
      const { arc: a, input } = await createIntegerCopier();
      const dev = await createLabJackDevice(client);
      const { key } = await createDraft(
        client,
        createConfig(dev.key, [
          createAnalogReadChannel("AIN0", { channel: input.key }),
        ]),
      );
      const { container } = await renderRead({ client, taskKey: key });
      const readType = async () =>
        (await createTestClient().channels.retrieve(input.key)).dataType.toString();
      return { container, key, readType, name: a.name };
    };

    it("should name the automation, and deploy on confirm", async () => {
      const { container, key, readType, name } = await setup();
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      await clickDeploy(container);
      const dialog = within(await screen.findByRole("dialog"));
      expect(dialog.getByText(name)).toBeTruthy();
      expect(await readType()).toBe("int16");
      fireEvent.click(dialog.getByRole("button", { name: /^Deploy/ }));
      expect((await awaitCommand(streamer, key)).type).toBe("start");
      expect(await readType()).toBe("float32");
    });

    it("should change nothing on Cancel, and let the user start again", async () => {
      const { container, readType } = await setup();
      await clickDeploy(container);
      const dialog = within(await screen.findByRole("dialog"));
      fireEvent.click(dialog.getByRole("button", { name: /^Cancel/ }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
      await clickDeploy(container);
      await screen.findByRole("dialog");
      expect(await readType()).toBe("int16");
    });
  });

  it("should tare a float channel from its button while the task runs", async () => {
    const dev = await createLabJackDevice(client);
    const float = await client.channels.create({
      name: uniqueName("tare"),
      dataType: "float32",
      virtual: true,
    });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0", { channel: float.key })]),
    );
    await reportTaskRunning(client, draft);
    const args = await awaitTare(client, draft.key, async () => {
      const { container } = await renderRead({ client, taskKey: draft.key });
      fireEvent.click(await findIconButton(container, "tare"));
    });
    expect(args).toEqual({ keys: [float.key] });
  });

  it("should prompt for a selection when the form carries no device", async () => {
    await createLabJackDevice(client);
    const draft = await createDraft(client, createConfig(undefined, []));
    await renderRead({ client, taskKey: draft.key });
    await screen.findByText("No device selected");
  });

  it("should prompt to configure an unconfigured device", async () => {
    const dev = await createLabJackDevice(client, { configured: false });
    const draft = await createDraft(client, createConfig(dev.key, []));
    await renderRead({ client, taskKey: draft.key });
    await waitFor(() => expect(screen.getByText(`Configure ${dev.name}`)).toBeTruthy());
  });

  it("should address each channel of a config built without explicit keys", async () => {
    const dev = await createLabJackDevice(client);
    // A client that leaves the key to the schema, the way every generated client and
    // every documented example does.
    const channels = ["alpha", "bravo", "charlie"].map((name, i) => ({
      ...LabJack.Task.createReadChannel("analog"),
      port: `AIN${i}`,
      name,
    }));
    const draft = await createDraft(client, createConfig(dev.key, channels));
    await renderRead({ client, taskKey: draft.key });
    for (const name of ["alpha", "bravo", "charlie"])
      await waitFor(() =>
        expect(screen.getAllByRole("option", { name: new RegExp(name) })).toHaveLength(
          1,
        ),
      );
  });

  it("should render channel ports using their model aliases when available", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createAnalogReadChannel("AIN0"),
        createAnalogReadChannel("AIN4"),
        createDigitalReadChannel("DIO8"),
      ]),
    );
    await renderRead({ client, taskKey: draft.key });
    await findChannelListItem("AIN0");
    await findChannelListItem("FIO4");
    await findChannelListItem("EIO0");
  });

  it("should fall back to the raw port when the model does not list it", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN999")]),
    );
    await renderRead({ client, taskKey: draft.key });
    await findChannelListItem("AIN999");
  });

  it("should show the AI detail form with its scale picker", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await waitFor(() => expect(screen.getByText("Max voltage")).toBeTruthy());
    expect(screen.getByRole("button", { name: "Library scale" })).toBeTruthy();
    expect(screen.queryByText("Scale by")).toBeNull();
  });

  it("should name only the scale in the redeploy tooltip", async () => {
    const s = await createScale(client);
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0", { scale: s.key })]),
    );
    await renderRead({ client, taskKey: draft.key });
    await reportTaskRunning(client, draft, "stale");
    await expectRedeployTooltip(
      `This task or the scale ${s.name} changed since deploy. Redeploy to apply.`,
    );
  });

  it("should start a new scale of an AI channel at the voltage range", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0", { range: 1 })]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await clickNewScale();
    const s = await awaitScaleOf(client, draft.key);
    expect(s.rawUnit).toBe("V");
    expect(s.curve).toMatchObject({ type: "map", raw: { lower: -1, upper: 1 } });
  });

  it("should warn when a TC channel picks a scale that takes volts", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const volts = await createScale(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createThermocoupleReadChannel("AIN0", { units: "C", scale: volts.key }),
      ]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    expect(
      await screen.findByText(`${volts.name} takes V, but this signal is in °C`),
    ).toBeTruthy();
  });

  it("should offer no scale for a digital channel", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalReadChannel("DIO4")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("FIO4"));
    expect(await screen.findByText("Channel type")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Library scale" })).toBeNull();
  });

  it("should show the thermocouple detail form for a TC channel", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createThermocoupleReadChannel("AIN0")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await waitFor(() => expect(screen.getByText("Thermocouple type")).toBeTruthy());
    expect(screen.getByText("Temperature units")).toBeTruthy();
    expect(screen.getByText("Negative channel")).toBeTruthy();
    // The port selector is the only control for the positive lead.
    expect(screen.queryByText("Positive channel")).toBeNull();
    expect(screen.getByText("CJC source")).toBeTruthy();
    expect(screen.getByText("CJC slope")).toBeTruthy();
    expect(screen.getByText("CJC offset")).toBeTruthy();
  });

  it("should offer the terminal CJC sensor and no negative channel on a T8", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T8_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createThermocoupleReadChannel("AIN0")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await waitFor(() => expect(screen.getByText("Thermocouple type")).toBeTruthy());
    expect(screen.queryByText("Negative channel")).toBeNull();
    fireEvent.click(await findDialogTriggerByText("Terminal"));
    expect(await screen.findByText("AIN1")).toBeTruthy();
    expect(screen.queryByText("Air")).toBeNull();
  });

  it("should offer ground and the port's pair as the negative channel on a T7", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN2")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN2"));
    await waitFor(() => expect(screen.getByText("Negative channel")).toBeTruthy());
    fireEvent.click(await findDialogTriggerByText("Ground"));
    expect(await screen.findByText("AIN3")).toBeTruthy();
  });

  it("should offer no max voltage or thermocouple on a T4", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T4_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await waitFor(() => expect(screen.getByText("Channel type")).toBeTruthy());
    expect(screen.queryByText("Max voltage")).toBeNull();
    expect(screen.queryByText("Negative channel")).toBeNull();
    fireEvent.click(await findDialogTriggerByText("Analog input"));
    expect(await screen.findByText("Digital input")).toBeTruthy();
    expect(screen.queryByText("Thermocouple")).toBeNull();
  });

  it("should refuse a T8 task with thermocouples above 250 Hz", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T8_MODEL });
    const draft = await createDraft(client, {
      ...createConfig(dev.key, [createThermocoupleReadChannel("AIN0")]),
      sampleRate: 500,
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    await clickDeploy(container);
    await expectFieldStatus(
      "Sample rate",
      "error",
      "A T8 task with thermocouples samples at 250 Hz or less",
    );
  });

  it("should allow a T7 task with thermocouples above 250 Hz", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(client, {
      ...createConfig(dev.key, [createThermocoupleReadChannel("AIN0")]),
      sampleRate: 500,
    });
    const { container } = await renderRead({ client, taskKey: draft.key });
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    expect(deployed.config.sampleRate).toBe(500);
  });

  it("should refuse a T7 task that maps a Mux80 port and an address line", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createAnalogReadChannel("AIN48"),
        createDigitalReadChannel("DIO21"),
      ]),
    );
    const { container } = await renderRead({ client, taskKey: draft.key });
    await clickDeploy(container);
    expect(
      await screen.findByText("DIO21 addresses the Mux80 that AIN48 uses"),
    ).toBeTruthy();
  });

  it("should show no extra detail fields for a DI channel", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createDigitalReadChannel("DIO8")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("EIO0"));
    await waitFor(() => expect(screen.getByText("Channel type")).toBeTruthy());
    expect(screen.queryByText("Max voltage")).toBeNull();
    expect(screen.queryByText("Thermocouple type")).toBeNull();
  });

  it("should swap the channel type and remap its port to the new port space", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await waitFor(() => expect(screen.getByText("Max voltage")).toBeTruthy());
    fireEvent.click(await findDialogTriggerByText("Analog input"));
    fireEvent.click(await screen.findByText("Digital input"));
    await waitFor(() => expect(screen.queryByText("Max voltage")).toBeNull());
    await waitFor(() => expect(screen.getAllByText("FIO0").length).toBeGreaterThan(0));
  });

  it("should drop the scale section when the channel swaps to an unscaled type", async () => {
    const dev = await createLabJackDevice(client, { model: LabJack.Device.T7_MODEL });
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0")]),
    );
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await waitFor(() =>
      expect(screen.getByText("Library scale", { selector: "label" })).toBeTruthy(),
    );
    fireEvent.click(await findDialogTriggerByText("Analog input"));
    fireEvent.click(await screen.findByText("Digital input"));
    await waitFor(() =>
      expect(screen.queryByText("Library scale", { selector: "label" })).toBeNull(),
    );
    fireEvent.click(await findDialogTriggerByText("Digital input"));
    fireEvent.click(await screen.findByText("Thermocouple"));
    await waitFor(() =>
      expect(screen.getByText("Library scale", { selector: "label" })).toBeTruthy(),
    );
  });

  it("should create data channels and save the task", async () => {
    const dev = await createLabJackDevice(client);
    const namedChannel = uniqueName("lj_named");
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createAnalogReadChannel("AIN0"),
        createDigitalReadChannel("DIO8", { name: namedChannel }),
      ]),
    );
    const { container } = await renderRead({ client, taskKey: draft.key });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    expect(created.type).toBe(LabJack.Task.READ_TYPE);
    expect(created.rack).toBe(dev.rack);
    const [ai, di] = created.config.channels;
    expect(ai.channel).not.toBe(0);
    expect(di.channel).not.toBe(0);

    const { identifier } = dev;
    const aiChannel = await client.channels.retrieve(ai.channel);
    expect(aiChannel.name).toBe(`${identifier}_AIN0`);
    expect(aiChannel.dataType.toString()).toBe("float32");
    const diChannel = await client.channels.retrieve(di.channel);
    expect(diChannel.name).toBe(namedChannel);
    expect(diChannel.dataType.toString()).toBe("uint8");
  });

  it.each([
    ["an analog", createAnalogReadChannel("AIN0")],
    ["a thermocouple", createThermocoupleReadChannel("AIN0")],
  ])("should save the raw readings of %s input beside its values", async (_, ch) => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(client, createConfig(dev.key, [ch]));
    const { container } = await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    await saveRawReading();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    const [input] = config.channels;
    if (input.type === "digital") throw new Error("expected an input with a scale");
    await expectRawChannel(client, input);
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      LabJack.Task.useCreateRead,
      LabJack.Task.READ_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });
});

describe("Read ports", () => {
  const renderWith = async (
    channels: LabJack.Task.ReadChannel[],
    model?: LabJack.Device.Model,
  ) => {
    const dev = await createLabJackDevice(client, { model });
    const draft = await createDraft(client, createConfig(dev.key, channels));
    const rendered = await renderRead({ client, taskKey: draft.key });
    return { dev, draft, ...rendered };
  };

  const savedPorts = async (key: string) => {
    const { channels } = await readConfig(key);
    return channels.map(({ type, port }) => [type, port]);
  };

  const cell = (name: string, group: string) =>
    within(screen.getByRole("group", { name: group })).getByRole("button", { name });

  const openPorts = async () => {
    fireEvent.click(await screen.findByText("Ports"));
    await screen.findByRole("group", { name: "Analog inputs" });
  };

  it("should set the channel's port from a click on the grid", async () => {
    const { draft } = await renderWith([createAnalogReadChannel("AIN0")]);
    fireEvent.click(await findChannelListItem("AIN0"));
    await screen.findByRole("group", { name: "AIN0 to AIN3" });
    expect(cell("AIN0", "AIN0 to AIN3").getAttribute("aria-pressed")).toBe("true");
    fireEvent.click(cell("AIN2", "AIN0 to AIN3"));
    await waitFor(() =>
      expect(cell("AIN2", "AIN0 to AIN3").getAttribute("aria-pressed")).toBe("true"),
    );
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([["analog", "AIN2"]]),
    );
  });

  it("should keep the channel when its port changes", async () => {
    const { key } = await client.channels.create({
      name: uniqueName("lj_kept"),
      dataType: "float32",
    });
    const { draft } = await renderWith([
      createAnalogReadChannel("AIN0", { channel: key }),
    ]);
    fireEvent.click(await findChannelListItem("AIN0"));
    await screen.findByRole("group", { name: "AIN0 to AIN3" });
    fireEvent.click(cell("AIN2", "AIN0 to AIN3"));
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: LabJack.Task.READ_SCHEMAS,
      });
      expect(config.channels).toMatchObject([{ port: "AIN2", channel: key }]);
    });
  });

  it("should add a channel on the lowest free port", async () => {
    const { draft } = await renderWith([
      createAnalogReadChannel("AIN0"),
      createAnalogReadChannel("AIN1"),
    ]);
    fireEvent.click(await screen.findByText("Add channel"));
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["analog", "AIN0"],
        ["analog", "AIN1"],
        ["analog", "AIN2"],
      ]),
    );
  });

  it("should save the raw readings of a copy to a channel of its own", async () => {
    const name = uniqueName("tank");
    const [ch, raw] = await client.channels.create(
      [name, `${name}_raw`].map((n) => ({
        name: n,
        dataType: "float32",
        virtual: true,
      })),
    );
    const source = {
      ...createAnalogReadChannel("AIN0"),
      channel: ch.key,
      raw: { channel: raw.key },
    };
    const { draft } = await renderWith([source]);
    fireEvent.click(await screen.findByText("Add channel"));
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: LabJack.Task.READ_SCHEMAS,
      });
      expect(config.channels).toMatchObject([
        { channel: ch.key, raw: { channel: raw.key } },
        { port: "AIN1", channel: 0, raw: { channel: 0 } },
      ]);
    });
  });

  it("should move a channel to the lowest free port of its new type", async () => {
    const { draft } = await renderWith([
      createAnalogReadChannel("AIN0"),
      createDigitalReadChannel("DIO4"),
    ]);
    fireEvent.click(await findChannelListItem("AIN0"));
    fireEvent.click(await findDialogTriggerByText("Analog input"));
    fireEvent.click(await screen.findByText("Digital input"));
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["digital", "DIO5"],
        ["digital", "DIO4"],
      ]),
    );
  });

  it("should add a channel on a free port, of the type the port takes", async () => {
    const { draft } = await renderWith([createThermocoupleReadChannel("AIN0")]);
    await openPorts();
    fireEvent.click(cell("AIN1", "Analog inputs"));
    await waitFor(async () => expect(await savedPorts(draft.key)).toHaveLength(2));
    fireEvent.click(
      within(screen.getByRole("group", { name: "Digital inputs" })).getByRole(
        "button",
        { name: "FIO5" },
      ),
    );
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["thermocouple", "AIN0"],
        ["thermocouple", "AIN1"],
        ["digital", "DIO5"],
      ]),
    );
    expect(cell("FIO5", "Digital inputs").getAttribute("aria-pressed")).toBe("true");
  });

  it("should put the channel of a free port in the folder of the selected one", async () => {
    const { draft } = await renderWith([
      createAnalogReadChannel("AIN0", { name: "engine.fuel" }),
      createAnalogReadChannel("AIN1", { name: "thrust.load" }),
    ]);
    await openPorts();
    fireEvent.click(cell("AIN0", "Analog inputs"));
    await waitFor(() =>
      expect(cell("AIN0", "Analog inputs").getAttribute("aria-pressed")).toBe("true"),
    );
    fireEvent.click(cell("AIN2", "Analog inputs"));
    await waitFor(async () =>
      expect((await readConfig(draft.key)).channels.map(({ name }) => name)).toEqual([
        "engine.fuel",
        "thrust.load",
        "engine.",
      ]),
    );
  });

  it("should select the channel on a used port", async () => {
    await renderWith([
      createAnalogReadChannel("AIN0", { name: "chan_first" }),
      createAnalogReadChannel("AIN1", { name: "chan_second" }),
    ]);
    await openPorts();
    fireEvent.click(cell("AIN1", "Analog inputs"));
    await waitFor(() =>
      expect(cell("AIN1", "Analog inputs").getAttribute("aria-pressed")).toBe("true"),
    );
    expect(cell("AIN0", "Analog inputs").getAttribute("aria-pressed")).toBe("false");
    expect(screen.getByText("Port AIN1")).toBeTruthy();
  });

  it("should mark a port that two channels share", async () => {
    await renderWith([
      createAnalogReadChannel("AIN0"),
      createAnalogReadChannel("AIN0"),
    ]);
    await openPorts();
    expect(cell("AIN0", "Analog inputs").className).toContain(
      "console-port-grid__cell--conflict",
    );
    expect(treatment(screen.getByText("1 of 12 ports used"))).toBe("numeric");
  });

  it("should open the channel's menu on a used port", async () => {
    const { draft } = await renderWith([createAnalogReadChannel("AIN0")]);
    await openPorts();
    fireEvent.contextMenu(cell("AIN0", "Analog inputs"));
    fireEvent.click(await screen.findByText("Remove"));
    await waitFor(async () => expect(await savedPorts(draft.key)).toEqual([]));
    expect(cell("AIN0", "Analog inputs").className).toContain(
      "console-port-grid__cell--free",
    );
  });

  it("should add a channel from the menu of a free port or of the title", async () => {
    const { draft } = await renderWith([createAnalogReadChannel("AIN0")]);
    await openPorts();
    fireEvent.contextMenu(cell("AIN3", "Analog inputs"));
    fireEvent.click(await screen.findByText("Add channel"));
    await waitFor(async () => expect(await savedPorts(draft.key)).toHaveLength(2));
    fireEvent.contextMenu(screen.getByText("Analog inputs"));
    fireEvent.click(await screen.findByText("Add channel"));
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["analog", "AIN0"],
        ["analog", "AIN3"],
        ["analog", "AIN1"],
      ]),
    );
  });

  it.each([
    ["an analog", createAnalogReadChannel("AIN4"), "Digital inputs", 16],
    ["a digital", createDigitalReadChannel("DIO4"), "Analog inputs", 12],
  ])(
    "should mark the terminal %s channel holds as used in the other type",
    async (_, ch, other, total) => {
      await renderWith([ch]);
      await openPorts();
      expect(cell("FIO4", other).className).toContain("console-port-grid__cell--used");
      const section = screen.getByRole("group", { name: other });
      expect(within(section).getByText(`1 of ${total} ports used`)).toBeTruthy();
    },
  );

  it.each([
    ["analog", [createAnalogReadChannel("AIN4"), createDigitalReadChannel("DIO4")]],
    ["digital", [createDigitalReadChannel("DIO4"), createAnalogReadChannel("AIN4")]],
  ])(
    "should mark a terminal two types share as a conflict, with the %s channel first",
    async (_, channels) => {
      await renderWith(channels);
      await openPorts();
      for (const section of ["Analog inputs", "Digital inputs"])
        expect(cell("FIO4", section).className).toContain(
          "console-port-grid__cell--conflict",
        );
      fireEvent.click(cell("FIO4", "Analog inputs"));
      expect(await screen.findByText("Another channel uses FIO4")).toBeTruthy();
    },
  );

  it("should skip a terminal another type holds when it adds a channel", async () => {
    const { draft } = await renderWith([
      createAnalogReadChannel("AIN4"),
      createDigitalReadChannel("DIO6"),
    ]);
    fireEvent.click(await findChannelListItem("FIO6"));
    fireEvent.click(screen.getByText("Add channel"));
    await waitFor(async () =>
      expect(await savedPorts(draft.key)).toEqual([
        ["analog", "AIN4"],
        ["digital", "DIO6"],
        ["digital", "DIO5"],
      ]),
    );
  });

  describe("negative channels", () => {
    const savedNegChans = async (key: string) => {
      const saved = await client.tasks.retrieve({
        key,
        schemas: LabJack.Task.READ_SCHEMAS,
      });
      return saved.config.channels.map((ch) =>
        ch.type === "digital" ? null : ch.negChan,
      );
    };

    it("should write the pair, then an absent negative channel for ground", async () => {
      const { draft } = await renderWith(
        [createAnalogReadChannel("AIN2")],
        LabJack.Device.T7_MODEL,
      );
      fireEvent.click(await findChannelListItem("AIN2"));
      fireEvent.click(await findDialogTriggerByText("Ground"));
      fireEvent.click(await screen.findByText("AIN3"));
      await waitFor(async () => expect(await savedNegChans(draft.key)).toEqual([3]));
      fireEvent.click(await findDialogTriggerByText("AIN3"));
      fireEvent.click(await screen.findByText("Ground"));
      await waitFor(async () =>
        expect(await savedNegChans(draft.key)).toEqual([undefined]),
      );
    });

    it.each([
      ["the pair of its new port", 3, 5],
      ["ground", undefined, undefined],
    ])("should keep a moved channel on %s", async (_, negChan, expected) => {
      const { draft } = await renderWith(
        [createAnalogReadChannel("AIN2", { negChan })],
        LabJack.Device.T7_MODEL,
      );
      fireEvent.click(await findChannelListItem("AIN2"));
      fireEvent.click(cell("AIN4", "AIN0 to AIN13"));
      await waitFor(async () =>
        expect(await savedNegChans(draft.key)).toEqual([expected]),
      );
    });

    it.each([
      ["the pair of its new port", 3, 5],
      ["an absent negative channel", undefined, undefined],
    ])("should give a channel added on a port %s", async (_, negChan, expected) => {
      const { draft } = await renderWith(
        [createAnalogReadChannel("AIN2", { negChan })],
        LabJack.Device.T7_MODEL,
      );
      await openPorts();
      fireEvent.contextMenu(cell("AIN4", "Analog inputs"));
      fireEvent.click(await screen.findByText("Add channel"));
      await waitFor(async () =>
        expect(await savedNegChans(draft.key)).toEqual([negChan, expected]),
      );
    });
  });

  it("should keep the ports of each type on their own terminals on a T7", async () => {
    await renderWith(
      [createAnalogReadChannel("AIN4"), createDigitalReadChannel("DIO4")],
      LabJack.Device.T7_MODEL,
    );
    await openPorts();
    expect(cell("AIN4", "Analog inputs").className).toContain(
      "console-port-grid__cell--used",
    );
    expect(cell("FIO4", "Digital inputs").className).toContain(
      "console-port-grid__cell--used",
    );
  });

  it("should split the ports of each type into a bank for each terminal prefix", async () => {
    await renderWith([createAnalogReadChannel("AIN0")]);
    await openPorts();
    const banks = (section: string) =>
      within(screen.getByRole("group", { name: section }))
        .getAllByRole("group")
        .map((g) => g.getAttribute("aria-label"));
    expect(banks("Analog inputs")).toEqual([
      "AIN0 to AIN3",
      "FIO4 to FIO7",
      "EIO0 to EIO3",
    ]);
    expect(banks("Digital inputs")).toEqual([
      "FIO4 to FIO7",
      "EIO0 to EIO7",
      "CIO0 to CIO3",
    ]);
  });

  it("should label each port by the number of its terminal", async () => {
    await renderWith([createAnalogReadChannel("AIN0")]);
    await openPorts();
    const bank = within(screen.getByRole("group", { name: "Analog inputs" })).getByRole(
      "group",
      { name: "FIO4 to FIO7" },
    );
    expect(
      within(bank)
        .getAllByRole("button")
        .map((b) => [b.getAttribute("aria-label"), b.textContent]),
    ).toEqual([
      ["FIO4", "4"],
      ["FIO5", "5"],
      ["FIO6", "6"],
      ["FIO7", "7"],
    ]);
  });

  it("should name the channels on a port in its tooltip", async () => {
    await renderWith([
      createAnalogReadChannel("AIN0", { name: "chan_a" }),
      createAnalogReadChannel("AIN1", { name: "chan_b" }),
      createAnalogReadChannel("AIN1", { name: "chan_c" }),
    ]);
    await openPorts();
    for (const [port, tooltip] of [
      ["AIN0", "AIN0: chan_a"],
      ["AIN1", "AIN1 is used by chan_b and chan_c"],
      ["AIN2", "Add a channel on AIN2"],
    ]) {
      const target = cell(port, "Analog inputs");
      fireEvent.pointerOver(target, { pointerType: "mouse" });
      expect(await screen.findByText(tooltip)).toBeTruthy();
      fireEvent.pointerOut(target, { pointerType: "mouse" });
    }
  });

  it("should split the Mux80 ports into a bank for each connector", async () => {
    await renderWith([createAnalogReadChannel("AIN0")], LabJack.Device.T7_MODEL);
    await openPorts();
    const section = within(screen.getByRole("group", { name: "Analog inputs" }));
    expect(
      section.getAllByRole("group").map((g) => g.getAttribute("aria-label")),
    ).toEqual([
      "AIN0 to AIN13",
      "AIN48 to AIN71",
      "AIN72 to AIN95",
      "AIN96 to AIN119",
      "AIN120 to AIN127",
    ]);
    for (const connector of ["X3", "X4", "X5", "X2"])
      expect(section.getByText(`AIN (Mux80 ${connector})`)).toBeTruthy();
  });

  it("should lay a bank out eight ports to a row", async () => {
    await renderWith([createAnalogReadChannel("AIN0")], LabJack.Device.T7_MODEL);
    await openPorts();
    const bank = (section: string, name: string) =>
      within(screen.getByRole("group", { name: section })).getByRole("group", { name });
    const layout = (grid: HTMLElement) =>
      [...grid.children].map((g) => [
        (g as HTMLElement).style.gridTemplateColumns,
        within(g as HTMLElement).getAllByRole("button").length,
      ]);
    const x3 = bank("Analog inputs", "AIN48 to AIN71");
    expect(layout(x3)).toEqual([["repeat(8, var(--pluto-port-width))", 24]]);
    expect(layout(bank("Digital inputs", "MIO0 to MIO2"))).toEqual([
      ["repeat(3, var(--pluto-port-width))", 3],
    ]);
    const last = within(x3).getByRole("button", { name: "AIN71" });
    expect([last.style.gridRow, last.style.gridColumn]).toEqual(["3", "8"]);
  });

  describe("Mux80 tabs", () => {
    const tab = (name: string) => screen.getByRole("button", { name });

    it("should show only the connector of the channel's port", async () => {
      await renderWith([createAnalogReadChannel("AIN100")], LabJack.Device.T7_MODEL);
      fireEvent.click(await findChannelListItem("AIN100"));
      await screen.findByRole("group", { name: "AIN96 to AIN119" });
      expect(tab("X5 96–119").getAttribute("aria-pressed")).toBe("true");
      expect(screen.queryByRole("group", { name: "AIN48 to AIN71" })).toBeNull();
    });

    it("should move a channel to a port on another connector", async () => {
      const { draft } = await renderWith(
        [createAnalogReadChannel("AIN100")],
        LabJack.Device.T7_MODEL,
      );
      fireEvent.click(await findChannelListItem("AIN100"));
      fireEvent.click(await screen.findByRole("button", { name: "X3 48–71" }));
      fireEvent.click(cell("AIN50", "AIN48 to AIN71"));
      await waitFor(async () =>
        expect(await savedPorts(draft.key)).toEqual([["analog", "AIN50"]]),
      );
      expect(tab("X3 48–71").getAttribute("aria-pressed")).toBe("true");
    });

    it("should open each channel on the connector of its own port", async () => {
      await renderWith(
        [createAnalogReadChannel("AIN0"), createAnalogReadChannel("AIN100")],
        LabJack.Device.T7_MODEL,
      );
      fireEvent.click(await findChannelListItem("AIN100"));
      fireEvent.click(await screen.findByRole("button", { name: "X3 48–71" }));
      fireEvent.click(await findChannelListItem("AIN0"));
      await screen.findByRole("group", { name: "AIN0 to AIN13" });
      expect(tab("AIN 0–13").getAttribute("aria-pressed")).toBe("true");
    });

    it("should show every bank of ports that need no accessory", async () => {
      await renderWith([createDigitalReadChannel("DIO0")], LabJack.Device.T7_MODEL);
      fireEvent.click(await findChannelListItem("FIO0"));
      await screen.findByRole("group", { name: "FIO0 to FIO7" });
      expect(screen.getByRole("group", { name: "MIO0 to MIO2" })).toBeTruthy();
      expect(screen.queryByRole("button", { name: "FIO 0–7" })).toBeNull();
    });
  });

  describe("disabled channels", () => {
    it("should show a port a disabled channel holds as used and disabled", async () => {
      await renderWith([
        createAnalogReadChannel("AIN0"),
        createAnalogReadChannel("AIN2", { disabled: true, name: "chan_off" }),
      ]);
      await openPorts();
      const port = cell("AIN2", "Analog inputs");
      expect(port.className).toContain("console-port-grid__cell--used");
      expect(port.className).toContain("console-port-grid__cell--disabled");
      fireEvent.pointerOver(port, { pointerType: "mouse" });
      expect(await screen.findByText("AIN2: chan_off (disabled)")).toBeTruthy();
      fireEvent.pointerOut(port, { pointerType: "mouse" });
      fireEvent.contextMenu(port);
      expect(await screen.findByText("Enable")).toBeTruthy();
    });

    it("should show no conflict for a terminal a disabled channel shares until it is enabled", async () => {
      await renderWith([
        createAnalogReadChannel("AIN4", { disabled: true, name: "chan_off" }),
        createDigitalReadChannel("DIO4", { name: "chan_on" }),
      ]);
      await openPorts();
      for (const section of ["Analog inputs", "Digital inputs"]) {
        const port = cell("FIO4", section);
        expect(port.className).toContain("console-port-grid__cell--used");
        expect(port.className).not.toContain("console-port-grid__cell--conflict");
      }
      fireEvent.click(screen.getByText("List"));
      expect(screen.queryByText("Another channel uses FIO4")).toBeNull();
      fireEvent.click(
        within(await findChannelListItem("chan_off")).getByLabelText("Enabled"),
      );
      expect(await screen.findByText("Another channel uses FIO4")).toBeTruthy();
    });

    it("should deploy a disabled channel on a terminal another type uses", async () => {
      const { container, draft } = await renderWith([
        createAnalogReadChannel("AIN4", { disabled: true }),
        createDigitalReadChannel("DIO4"),
      ]);
      await deployAndAwaitTask(client, container, draft.key);
    });

    it("should redeploy a named disabled channel on a terminal an enabled channel uses", async () => {
      const dev = await createLabJackDevice(client);
      const firstDraft = await createDraft(
        client,
        createConfig(dev.key, [
          createAnalogReadChannel("AIN4"),
          createDigitalReadChannel("DIO4", {
            disabled: true,
            name: uniqueName("chan_off"),
          }),
        ]),
      );
      const first = await renderRead({ client, taskKey: firstDraft.key });
      const { config } = await deployAndAwaitTask(
        client,
        first.container,
        firstDraft.key,
        LabJack.Task.READ_SCHEMAS,
      );
      first.unmount();
      // A task that stays would ask the second one to take its channels.
      await client.tasks.delete(firstDraft.key);
      const secondDraft = await createDraft(client, config);
      const second = await renderRead({ client, taskKey: secondDraft.key });
      await deployAndAwaitTask(client, second.container, secondDraft.key);
    });

    it("should add a channel on the next port past one a disabled channel holds", async () => {
      const { draft } = await renderWith([
        createAnalogReadChannel("AIN0", { disabled: true }),
      ]);
      fireEvent.click(await screen.findByText("Add channel"));
      await waitFor(async () =>
        expect(await savedPorts(draft.key)).toEqual([
          ["analog", "AIN0"],
          ["analog", "AIN1"],
        ]),
      );
    });
  });
});

describe("Read channel names", () => {
  it("should show the name deploying gives each channel in the list", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [createAnalogReadChannel("AIN0")]),
    );
    await renderRead({ client, taskKey: draft.key });
    const item = await findChannelListItem(`${dev.identifier}_AIN0`);
    expect(within(item).queryByText("No channel")).toBeNull();
  });

  it("should not mark a disabled channel on a port another channel uses as new", async () => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(
      client,
      createConfig(dev.key, [
        createAnalogReadChannel("AIN0", { disabled: true, name: "spare" }),
        createAnalogReadChannel("AIN0", { name: "main" }),
      ]),
    );
    await renderRead({ client, taskKey: draft.key });
    const main = await findChannelListItem("main");
    expect(within(main).getByRole("img", { name: "New channel" })).toBeTruthy();
    const spare = await findChannelListItem("spare");
    expect(within(spare).queryByRole("img", { name: "New channel" })).toBeNull();
  });
});

describe("Read channel field", () => {
  const nameOf = async (key: channel.Key): Promise<string> =>
    (await client.channels.retrieve(key)).name;

  const createFloat = async (): Promise<channel.Channel> =>
    await client.channels.create({ name: uniqueName("lj_pick"), dataType: "float32" });

  const openField = async (channels: LabJack.Task.ReadChannel[]) => {
    const dev = await createLabJackDevice(client);
    const draft = await createDraft(client, createConfig(dev.key, channels));
    const { container } = await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem(channels[0].port));
    // The field offers channels once the Core says which data types fit.
    const [{ name, port }] = channels;
    await screen.findByPlaceholderText(name || `${dev.identifier}_${port}`);
    return { dev, draft, container };
  };

  const pick = async (from: string, to: string): Promise<void> =>
    await selectFromDropdown(from, to, "Search channels...");

  it("should read into the channel that the user picks", async () => {
    const picked = await createFloat();
    const { draft, container } = await openField([createAnalogReadChannel("AIN0")]);
    await pick("New channel", picked.name);
    expect(await findDialogTriggerByText(picked.name)).toBeTruthy();
    expect(screen.queryByLabelText("Channel name")).toBeNull();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    expect(config.channels[0].channel).toBe(picked.key);
  });

  it("should name the task that writes a channel, and hide what does not fit", async () => {
    // A search for the tag finds all four.
    const tag = uniqueName("lj_offer");
    const create = async (suffix: string, dataType = "float32") =>
      await client.channels.create({ name: `${tag}_${suffix}`, dataType });
    const fits = await create("fits");
    await create("text", "string");
    const held = await create("held");
    const sibling = await create("sibling");
    const other = await createLabJackDevice(client);
    const writer = await createDraft(
      client,
      createConfig(other.key, [createAnalogReadChannel("AIN0", { channel: held.key })]),
    );
    await openField([
      createAnalogReadChannel("AIN0"),
      createAnalogReadChannel("AIN1", { channel: sibling.key }),
    ]);
    fireEvent.click(await findDialogTriggerByText("New channel"));
    const search = await screen.findByPlaceholderText("Search channels...");
    fireEvent.change(search, { target: { value: tag } });
    const list = within(screen.getByRole("dialog"));
    await waitFor(() =>
      expect(list.getAllByRole("option").map((o) => o.textContent)).toEqual([
        fits.name,
        `${held.name}${writer.name}`,
        "Create channel",
      ]),
    );
  });

  describe("a channel that another task writes", () => {
    /** Opens a form on the channel of a task that reads it too, from another device. */
    const openShared = async (...others: LabJack.Task.ReadChannel[]) => {
      const { key, name } = await createFloat();
      const other = await createLabJackDevice(client);
      const old = await createDraft(
        client,
        createConfig(other.key, [
          createAnalogReadChannel("AIN3", { channel: key }),
          ...others,
        ]),
      );
      const dev = await createLabJackDevice(client);
      const draft = await createDraft(
        client,
        createConfig(dev.key, [createAnalogReadChannel("AIN0", { channel: key })]),
      );
      const { container } = await renderRead({ client, taskKey: draft.key });
      fireEvent.click(await findChannelListItem("AIN0"));
      return { name, old, draft, container };
    };

    const portsOf = async (key: task.Key): Promise<string[]> => {
      const { config } = await client.tasks.retrieve({
        key,
        schemas: LabJack.Task.READ_SCHEMAS,
      });
      return config.channels.map(({ port }) => port);
    };

    it("should say that a deploy can take it, and mark it in the list", async () => {
      const { old } = await openShared();
      await screen.findByText(`Deploying this task can take it from ${old.name}`);
      screen.getByRole("img", { name: "Another task writes this channel" });
    });

    it("should take it on Deploy", async () => {
      const { name, old, draft, container } = await openShared();
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      await clickDeploy(container);
      await screen.findByText(`Take ${name} from ${old.name}?`);
      fireEvent.click(findButton("Deploy"));
      await awaitCommand(streamer, draft.key, "start");
      expect(await portsOf(old.key)).toEqual([]);
      expect(await portsOf(draft.key)).toEqual(["AIN0"]);
      await waitFor(() =>
        expect(
          screen.queryByRole("img", { name: "Another task writes this channel" }),
        ).toBeNull(),
      );
    });

    it("should not start when the other task fails to restart", async () => {
      const { key: text } = await client.channels.create({
        name: uniqueName("lj_text"),
        dataType: "string",
      });
      const { old, draft, container } = await openShared(
        createAnalogReadChannel("AIN4", { channel: text }),
      );
      await reportTaskRunning(client, old);
      const streamer = await client.openStreamer(task.COMMAND_CHANNEL_NAME);
      onTestFinished(() => streamer.close());
      await clickDeploy(container);
      await screen.findByText(/and restarts$/);
      fireEvent.click(findButton("Deploy"));
      await screen.findAllByText(`Failed to restart ${old.name}:`, { exact: false });
      expect(await portsOf(old.key)).toEqual(["AIN4"]);
      // Commands arrive in order, so a start of the form would come before this stop.
      await client.tasks.executeCommand({ task: draft.key, type: "stop" });
      await awaitCommand(streamer, draft.key, "stop");
    });

    it("should ask nothing to start a config that the task ran before", async () => {
      const { old, draft, container } = await openShared();
      await client.statuses.set(
        createTaskStatus({
          owner: task.resourceID(draft.key),
          details: { running: false, configHash: draft.configHash, rack: draft.rack },
        }),
      );
      await waitFor(async () =>
        expect(
          (await client.tasks.retrieve(draft.key)).status?.details.configHash,
        ).toBe(draft.configHash),
      );
      await deployAndAwaitTask(client, container, draft.key);
      expect(await portsOf(old.key)).toEqual(["AIN3"]);
    });
  });

  it("should list the channels by name", async () => {
    // The list draws only its first rows, and other specs share the Core. Names order
    // in lower case by code point, so the "0" puts these three before "_" and letters.
    const tag = `0_${uniqueName("lj_order")}`;
    const channels = await client.channels.create(
      ["c", "a", "b"].map((s) => ({ name: `${tag}_${s}`, dataType: "float32" })),
    );
    // Left behind, they fill the first rows when the spec repeats on one Core.
    onTestFinished(
      async () => await client.channels.delete(channels.map(({ key }) => key)),
    );
    await openField([createAnalogReadChannel("AIN0")]);
    fireEvent.click(await findDialogTriggerByText("New channel"));
    await screen.findByPlaceholderText("Search channels...");
    const list = within(screen.getByRole("dialog"));
    await waitFor(() =>
      expect(
        list
          .getAllByRole("option")
          .map((o) => o.textContent)
          .filter((name) => name?.startsWith(tag)),
      ).toEqual([`${tag}_a`, `${tag}_b`, `${tag}_c`]),
    );
  });

  it("should give the raw readings a new channel with another channel", async () => {
    const [value, raw, picked] = [
      await createFloat(),
      await createFloat(),
      await createFloat(),
    ];
    const { draft } = await openField([
      createAnalogReadChannel("AIN0"),
      createAnalogReadChannel("AIN1", {
        channel: value.key,
        raw: { channel: raw.key },
      }),
    ]);
    fireEvent.click(await findChannelListItem("AIN1"));
    await pick(value.name, picked.name);
    await waitFor(async () => {
      const [, input] = (await readConfig(draft.key)).channels;
      expect(input).toMatchObject({ channel: picked.key, raw: { channel: 0 } });
    });
  });

  it("should not turn raw readings on with another channel", async () => {
    const picked = await createFloat();
    const { draft } = await openField([createAnalogReadChannel("AIN0")]);
    await pick("New channel", picked.name);
    await waitFor(async () => {
      const [input] = (await readConfig(draft.key)).channels;
      expect(input.channel).toBe(picked.key);
      expect(input).not.toHaveProperty("raw");
    });
  });

  it("should say which name a new channel gets when its name is taken", async () => {
    const { name: taken } = await createFloat();
    const { draft, container } = await openField([createAnalogReadChannel("AIN0")]);
    fireEvent.change(screen.getByLabelText("Channel name"), {
      target: { value: taken },
    });
    expect(await screen.findByText(`Saves as ${taken}_2`)).toBeTruthy();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    expect(await nameOf(config.channels[0].channel)).toBe(`${taken}_2`);
  });

  it("should show a virtual channel that a script gave the task", async () => {
    const { key, name } = await client.channels.create({
      name: uniqueName("lj_virtual"),
      dataType: "float32",
      virtual: true,
    });
    const dev = await createLabJackDevice(client);
    const channels = [{ ...createAnalogReadChannel("AIN0"), channel: key }];
    const draft = await createDraft(client, createConfig(dev.key, channels));
    await renderRead({ client, taskKey: draft.key });
    fireEvent.click(await findChannelListItem("AIN0"));
    const details = await findDetailsPane();
    expect(await within(details).findByText(name)).toBeTruthy();
    expect(screen.queryByLabelText("Channel name")).toBeNull();
  });

  it("should number the default name when another task has it", async () => {
    const dev = await createLabJackDevice(client);
    const config = createConfig(dev.key, [createAnalogReadChannel("AIN0")]);
    const first = await createDraft(client, config);
    await client.tasks.provision(first.key);
    const second = await createDraft(client, config);
    await renderRead({ client, taskKey: second.key });
    expect(await findChannelListItem(`${dev.identifier}_AIN0_2`)).toBeTruthy();
  });

  it("should mark the input whose name the Core refuses, and make nothing", async () => {
    const good = uniqueName("lj_good");
    const { draft, container } = await openField([
      createAnalogReadChannel("AIN0", { name: good }),
      createAnalogReadChannel("AIN1", { name: "tank..pressure" }),
    ]);
    await clickFailedDeploy(container);
    fireEvent.click(await findChannelListItem("AIN1"));
    expect(
      await within(await findDetailsPane()).findByText(
        /a folder in 'tank\.\.' has no name/i,
      ),
    ).toBeTruthy();
    expect((await readConfig(draft.key)).channels.map((c) => c.channel)).toEqual([
      0, 0,
    ]);
    expect(await client.channels.retrieve({ where: { name: { eq: good } } })).toEqual(
      [],
    );
  });

  it("should keep the channels of a task that deploys again", async () => {
    const { draft, container } = await openField([
      createAnalogReadChannel("AIN0"),
      createAnalogReadChannel("AIN0", { disabled: true }),
    ]);
    const first = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    expect(first.config.channels[0].channel).not.toBe(0);
    expect(first.config.channels[1].channel).toBe(0);
    const second = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    expect(second.config.channels.map((c) => c.channel)).toEqual(
      first.config.channels.map((c) => c.channel),
    );
  });

  it("should create a new channel in the folder that its name gives", async () => {
    const folder = await client.groups.create({
      name: uniqueName("lj_folder"),
      scope: "channel",
    });
    const { draft, container } = await openField([
      createAnalogReadChannel("AIN0", { name: `${folder.name}.level` }),
    ]);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      LabJack.Task.READ_SCHEMAS,
    );
    const created = await client.channels.retrieve(config.channels[0].channel);
    expect([created.name, created.group]).toEqual(["level", folder.key]);
  });
});
