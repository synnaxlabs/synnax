// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  ethercat,
  group,
  panel,
  project,
  rack,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { assert, beforeEach, describe, expect, it } from "vitest";
import type { z } from "zod";

import { EtherCAT } from "@/feature/ethercat";
import {
  createBusSlave,
  createCalibratedDescription,
  createDewesoftXSettings,
  createExcitationDescription,
  createIdentifier,
  createMaster,
  createPDOs,
  createRackSlaveFactory,
  createReachedStatus,
  createRepeatedNamePDOs,
  createSettingsDescription,
  createUnresolvedReadChannel,
  createWarningStatus,
  STATUS_ENTRY,
  STRAIN_ENTRY,
  STRAIN_SAMPLE_ENTRY,
} from "@/feature/ethercat/testutil";
import {
  createScale,
  expectRawChannel,
  pickScale,
  saveRawReading,
} from "@/platform/scale/testutil";
import {
  awaitEditableForm,
  awaitTare,
  clickDeploy,
  clickFailedDeploy,
  createWithHook,
  deployAndAwaitTask,
  expectNameError,
  findChannelListItem,
  findSectionSelect,
  getAddChannelButton,
  getChannelItemStatus,
  pickChannel,
  preloadForms,
  renderTaskFormTab,
  reportTaskRunning,
} from "@/platform/task/testutil";
import {
  createTestClientWithGrants,
  findDialogTriggerByText,
  findIconButton,
  pickOption,
} from "@/testutil";

const client = createTestClient();

const createRackSlave = createRackSlaveFactory(client);

await preloadForms(EtherCAT.Task.FORMS);

let testRack: rack.Rack;

// The Core marks each device of a rack disconnected once the rack is silent for 5 s, so
// each test gets a new rack.
beforeEach(async () => {
  testRack = await client.racks.create({ name: uniqueName("ecat_rack") });
});

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<EtherCAT.Task.ReadSchemas> = {
  name: "EtherCAT read task",
  type: EtherCAT.Task.READ_TYPE,
  config: EtherCAT.Task.READ_SCHEMAS.config.parse({}),
};

const createDraft = async (
  client: Synnax,
  config: z.infer<EtherCAT.Task.ReadSchemas["config"]>,
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, EtherCAT.Task.READ_SCHEMAS, {
    renameIfTaken: true,
  });

// The form renders read-only until the update grant lands, and a preview field renders
// no input, so wait for it to become editable before querying fields.
const renderRead = async (config: z.infer<EtherCAT.Task.ReadSchemas["config"]>) => {
  const draft = await createDraft(client, config);
  const rendered = await renderTaskFormTab(
    EtherCAT.Task.FORMS[EtherCAT.Task.READ_TYPE],
    { client, taskKey: draft.key },
  );
  await awaitEditableForm();
  return { ...rendered, draft };
};

/** Deploys a new read task with the config and unmounts its form. */
const deployRead = async (config: z.infer<EtherCAT.Task.ReadSchemas["config"]>) => {
  const rendered = await renderRead(config);
  const deployed = await deployAndAwaitTask(
    client,
    rendered.container,
    rendered.draft.key,
    EtherCAT.Task.READ_SCHEMAS,
  );
  rendered.unmount();
  return deployed;
};

const createRack = async () =>
  await client.racks.create({ name: uniqueName("ecat_rack") });

const THREE_INPUTS: ethercat.slave.InputEntry[] = [
  { name: "Status", index: 0x6000, subIndex: 1, bitLength: 16, dataType: "uint16" },
  { name: "Value", index: 0x6000, subIndex: 2, bitLength: 16, dataType: "int16" },
  { name: "Overrange", index: 0x6000, subIndex: 3, bitLength: 8, dataType: "uint8" },
].map((entry) => ({ ...entry, pdoIndex: 0x1a00 }));

const SCALE = await createScale(client);

const createStrainSlave = async () =>
  await createRackSlave(testRack.key, {
    identifier: createIdentifier(),
    pdos: { inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY], outputs: [] },
    settings: createSettingsDescription(),
  });

/** Creates a slave whose catalog calibrates the samples of {@link STRAIN_ENTRY}. */
const createCalibratedSlave = async () =>
  await createRackSlave(testRack.key, {
    identifier: createIdentifier(),
    pdos: { inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY], outputs: [] },
    settings: createCalibratedDescription(),
  });

/** Creates a slave that DewesoftX sets up and that sends no data only it reads. */
const createSharedSlave = async () => {
  const slave = await createRackSlave(testRack.key, {
    identifier: createIdentifier(),
    pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
    settings: createDewesoftXSettings(true),
  });
  await createReachedStatus(client, slave);
  return slave;
};

const MEASUREMENT = { index: 0x8040, subIndex: 1, dataType: "uint16", name: "" };
const RANGE = { index: 0x8040, subIndex: 3, dataType: "uint16", name: "" };
const EXCITATION = { index: 0x8040, subIndex: 0x1c, dataType: "float32", name: "" };
const POLARITY = { index: 0x8040, subIndex: 0x21, dataType: "uint16", name: "" };

describe("Read", () => {
  it("should tare a float channel from its button while the task runs", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const float = await client.channels.create({
      name: uniqueName("tare"),
      dataType: "float32",
      virtual: true,
    });
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
          channel: float.key,
        },
      ],
    });
    const args = await awaitTare(client, draft.key, async () => {
      await reportTaskRunning(client, draft);
      fireEvent.click(await findIconButton(container, "tare"));
    });
    expect(args).toEqual({ keys: [float.key] });
  });

  it("should render channels from the task row's config with their port labels", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
        createUnresolvedReadChannel(slave.key, "Input"),
      ],
    });
    expect(await screen.findByRole("option", { name: /0x6000:01/ })).toBeTruthy();
    expect(screen.getByRole("option", { name: /^Input/ })).toBeTruthy();
  });

  it("should show the entry picker and data type when a channel is selected", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { inputs } = createRepeatedNamePDOs();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, inputs[1])],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6010:01/ }));
    await waitFor(() => expect(screen.getByText("Device")).toBeTruthy());
    expect(await screen.findByText("Channel 2 › Input · 0x6010:01")).toBeTruthy();
    expect(screen.getByRole("button", { name: /^Entry/ })).toBeTruthy();
    expect(screen.getByText("Data type")).toBeTruthy();
    expect(screen.queryByText("Mode")).toBeNull();
  });

  it("should list each of eight repeated entry names apart in the picker", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { inputs } = createRepeatedNamePDOs();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, inputs[0])],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:01/ }));
    fireEvent.click(await screen.findByRole("button", { name: /^Entry/ }));
    for (let i = 0; i < 8; i++)
      expect(
        await screen.findByRole("option", {
          name: new RegExp(`Channel ${i + 1} › Input`),
        }),
      ).toBeTruthy();
    expect(screen.getAllByText("0x6070:01")).toHaveLength(1);
  });

  it("should list an address that two PDOs map only once", async () => {
    const value = { ...STATUS_ENTRY, name: "Value", pdoName: "Channel 1" };
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [value, { ...value, pdoName: "Compact" }], outputs: [] },
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, value)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:01/ }));
    fireEvent.click(await screen.findByRole("button", { name: /^Entry/ }));
    await waitFor(() =>
      expect(
        within(screen.getByRole("dialog")).getAllByRole("option", { name: /Value/ }),
      ).toHaveLength(1),
    );
    expect(screen.queryByText("Compact › Value")).toBeNull();
  });

  it("should set the address and data type of the entry picked", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { inputs } = createRepeatedNamePDOs();
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, inputs[0]),
          dataType: "uint16",
        },
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:01/ }));
    fireEvent.click(await screen.findByRole("button", { name: /^Entry/ }));
    fireEvent.click(await screen.findByRole("option", { name: /Channel 3 › Input/ }));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      expect(saved.config.channels[0]).toMatchObject({
        type: "entry",
        index: 0x6020,
        subIndex: 1,
        dataType: "uint8",
      });
    });
  });

  it("should save the scale picked for a selected channel", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:01/ }));
    await pickScale(SCALE.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      expect(saved.config.channels[0]).toMatchObject({ scale: SCALE.key });
    });
  });

  it("should save the raw readings of an entry beside its scaled values", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const entry = EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY);
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [{ ...entry, scale: SCALE.key }],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:01/ }));
    await saveRawReading();
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    const [input] = config.channels;
    if (input.type !== "entry") throw new Error("expected an entry");
    await expectRawChannel(client, input);
  });

  it("should calibrate a picked entry that the Driver calibrates", async () => {
    const slave = await createCalibratedSlave();
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_SAMPLE_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6040:01/ }));
    expect(await screen.findByText("Data type")).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: /^Entry/ }));
    fireEvent.click(await screen.findByRole("option", { name: /Channel 1 › Value/ }));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      expect(saved.config.channels[0]).toMatchObject({
        index: 0x6030,
        subIndex: 1,
        calibrated: true,
      });
    });
    expect(screen.queryByText("Data type")).toBeNull();
  });

  it("should stop calibrating a channel moved to a slave that does not calibrate it", async () => {
    const calibrating = await createCalibratedSlave();
    const plain = await createStrainSlave();
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(calibrating.key, STRAIN_ENTRY),
          calibrated: true,
        },
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    fireEvent.click(await findDialogTriggerByText(calibrating.name));
    await pickOption(plain.name, "Search EtherCAT slaves...");
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      expect(saved.config.channels[0]).toMatchObject({
        device: plain.key,
        calibrated: false,
      });
    });
    expect(await screen.findByText("Data type")).toBeTruthy();
  });

  it("should save the setting picked for an entry that the catalog describes", async () => {
    const slave = await createStrainSlave();
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    expect(screen.queryByText("Excitation voltage")).toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: /^Measurement/ }));
    fireEvent.click(await screen.findByRole("option", { name: /Bridge/ }));
    expect(await screen.findByText("Excitation voltage")).toBeTruthy();
    expect(
      await screen.findByText("A bridge needs an excitation voltage above 0 V."),
    ).toBeTruthy();
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      expect(saved.config.startupParameters).toEqual([
        {
          key: expect.any(String),
          device: slave.key,
          parameters: [
            { ...MEASUREMENT, value: 6 },
            { ...RANGE, value: 0 },
            { ...EXCITATION, value: 0 },
          ],
        },
      ]);
    });
  });

  it("should keep the key of the settings of a slave when one of them changes", async () => {
    const slave = await createStrainSlave();
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
      startupParameters: [
        { key: "held", device: slave.key, parameters: [{ ...MEASUREMENT, value: 0 }] },
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    fireEvent.click(await screen.findByRole("button", { name: /^Measurement/ }));
    fireEvent.click(await screen.findByRole("option", { name: /Bridge/ }));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      expect(saved.config.startupParameters).toEqual([
        {
          key: "held",
          device: slave.key,
          parameters: expect.arrayContaining([{ ...MEASUREMENT, value: 6 }]),
        },
      ]);
    });
  });

  it("should name a channel in the list by its entry, then its address", async () => {
    const slave = await createSharedSlave();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    expect(
      await screen.findByRole("option", { name: /^Value 0x6030:01/ }),
    ).toBeTruthy();
  });

  it("should show the settings that DewesoftX holds for a channel of a slave it sets up", async () => {
    const settings = createDewesoftXSettings(true);
    settings.channels = settings.channels.map((input) => ({
      ...input,
      settings: input.settings.map((f) =>
        f.index === MEASUREMENT.index && f.subIndex === MEASUREMENT.subIndex
          ? { ...f, value: 6 }
          : f,
      ),
    }));
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
      settings,
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    expect(
      await screen.findByText(
        "DewesoftX sets these values. Synnax does not change them.",
      ),
    ).toBeTruthy();
    const measurement = screen.getByRole("button", { name: /^Measurement/ });
    expect(measurement.getAttribute("aria-disabled")).toBe("true");
    expect(measurement.textContent).toContain("Bridge");
    expect(screen.getByLabelText<HTMLInputElement>("Excitation voltage").disabled).toBe(
      true,
    );
    expect(
      screen.queryByText("A bridge needs an excitation voltage above 0 V."),
    ).toBeNull();
  });

  it("should show no value for a setting that the scan did not read on a slave that DewesoftX sets up", async () => {
    const slave = await createSharedSlave();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    const measurement = await screen.findByRole("button", { name: /^Measurement/ });
    expect(measurement.getAttribute("aria-disabled")).toBe("true");
    expect(measurement.textContent).not.toContain("Voltage");
  });

  it("should mark a channel on a slave that DewesoftX sets up and offer the switch in its details", async () => {
    const slave = await createSharedSlave();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    const option = await screen.findByRole("option", { name: /0x6030:01/ });
    await waitFor(() => expect(getChannelItemStatus(option)).toBe("warning"));
    expect(screen.queryByText(/is set up for DewesoftX/)).toBeNull();
    fireEvent.click(option);
    expect(await screen.findByText("DewesoftX sets up this device")).toBeTruthy();
    expect(
      screen.getByText("Switch it to Synnax before you use it in a task."),
    ).toBeTruthy();
    expect(
      await screen.findByRole("button", { name: "Switch to Synnax" }),
    ).toBeTruthy();
  });

  it("should ask to connect a slave that DewesoftX sets up before the switch", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
      settings: createDewesoftXSettings(true),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    expect(
      await screen.findByText(
        "Connect the device, then switch it to Synnax before you use it in a task.",
      ),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Switch to Synnax" })).toBeNull();
  });

  it("should ask to set up in DewesoftX a slave that Synnax cannot switch", async () => {
    const settings = createDewesoftXSettings(true);
    if (settings.mode == null) throw new Error("DewesoftX settings have no mode");
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
      settings: { ...settings, mode: { ...settings.mode, switch: [] } },
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    expect(
      await screen.findByText(
        "Set it up for Synnax in DewesoftX before you use it in a task.",
      ),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Switch to Synnax" })).toBeNull();
  });

  it("should keep the DewesoftX step out of a task-wide error", async () => {
    const shared = await createSharedSlave();
    const other = await createBusSlave(
      client,
      await createMaster(client, testRack.key),
      {
        pdos: createPDOs(),
      },
    );
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(shared.key, STRAIN_ENTRY),
        EtherCAT.Task.createEntryReadChannel(other.key, STATUS_ENTRY),
      ],
    });
    expect(
      await screen.findByText(
        "All modules must be on the same network. Pick modules on one network.",
      ),
    ).toBeTruthy();
    const option = screen.getByRole("option", { name: /0x6030:01/ });
    await waitFor(() => expect(getChannelItemStatus(option)).toBe("warning"));
  });

  it("should not mark a disabled channel on a slave that DewesoftX sets up", async () => {
    const shared = await createSharedSlave();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(shared.key, STRAIN_ENTRY),
        {
          ...EtherCAT.Task.createEntryReadChannel(shared.key, STRAIN_ENTRY),
          disabled: true,
        },
      ],
    });
    const [enabled, disabled] = await screen.findAllByRole("option", {
      name: /0x6030:01/,
    });
    await waitFor(() => expect(getChannelItemStatus(enabled)).toBe("warning"));
    expect(getChannelItemStatus(disabled)).toBeUndefined();
  });

  it("should mark a channel on a slave connected to bus 2 IN", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
      settings: createDewesoftXSettings(false, 2),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    const option = await screen.findByRole("option", { name: /0x6030:01/ });
    await waitFor(() => expect(getChannelItemStatus(option)).toBe("warning"));
  });

  it("should mark a channel on a switched slave until its power restarts", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
      settings: createDewesoftXSettings(false),
      switchedAt: 1_763_070_000_000_000_000,
    });
    await createWarningStatus(
      client,
      slave,
      "Waiting for a power restart",
      "Restart the power of the device.",
    );
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    const option = await screen.findByRole("option", { name: /0x6030:01/ });
    await waitFor(() => expect(getChannelItemStatus(option)).toBe("warning"));
    fireEvent.click(option);
    expect(await screen.findByText("Waiting for a power restart")).toBeTruthy();
  });

  it("should deploy a task on a slave in DewesoftX mode, as the form only warns", async () => {
    const slave = await createSharedSlave();
    const deployed = await deployRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    expect(deployed.config.channels[0].channel).not.toBe(0);
  });

  it("should note a moved excitation voltage until the next change", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
      settings: createExcitationDescription(),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
      startupParameters: [
        { key: "held", device: slave.key, parameters: [{ ...EXCITATION, value: 24 }] },
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    fireEvent.click(
      await screen.findByRole("button", { name: /^Excitation polarity/ }),
    );
    fireEvent.click(await screen.findByRole("option", { name: /Bipolar/ }));
    expect(
      await screen.findByText("Excitation voltage changed from 24 V to 12 V"),
    ).toBeTruthy();
    // The value stays at 12 V, so a change back to unipolar moves nothing.
    fireEvent.click(
      await screen.findByRole("button", { name: /^Excitation polarity/ }),
    );
    fireEvent.click(await screen.findByRole("option", { name: /Unipolar/ }));
    await waitFor(() =>
      expect(
        screen.queryByText("Excitation voltage changed from 24 V to 12 V"),
      ).toBeNull(),
    );
  });

  it("should start a held voltage past the limit of its field at the limit", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY], outputs: [] },
      settings: createExcitationDescription({
        polarity: 1,
        voltage: Math.fround(19.796932),
      }),
    });
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    const note = "Excitation voltage changed from 19.796932 V to 12 V";
    // A problem would hide the note.
    expect(await screen.findByText(note)).toBeTruthy();
    expect(screen.getByLabelText<HTMLInputElement>("Excitation voltage").value).toBe(
      "12",
    );
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(deployed.config.startupParameters).toEqual([
      {
        key: expect.any(String),
        device: slave.key,
        parameters: [
          { ...POLARITY, value: 1 },
          { ...EXCITATION, value: 12 },
        ],
      },
    ]);
    // The task now holds 12 V, so nothing moved it.
    await waitFor(() => expect(screen.queryByText(note)).toBeNull());
    expect(screen.getByLabelText<HTMLInputElement>("Excitation voltage").value).toBe(
      "12",
    );
  });

  it("should share the settings of an input between the entries that read it", async () => {
    const slave = await createStrainSlave();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY),
        EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_SAMPLE_ENTRY),
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    fireEvent.click(await screen.findByRole("button", { name: /^Measurement/ }));
    fireEvent.click(await screen.findByRole("option", { name: /Bridge/ }));
    fireEvent.click(await screen.findByRole("option", { name: /0x6040:01/ }));
    expect(
      await screen.findByRole("button", { name: /^Measurement.*Bridge/ }),
    ).toBeTruthy();
  });

  it("should show why an unresolved channel cannot run", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [createUnresolvedReadChannel(slave.key, "Input")],
    });
    fireEvent.click(await screen.findByRole("option", { name: /Input/ }));
    const addresses = Array.from(
      { length: 8 },
      (_, i) => `0x60${i}0:01 (Channel ${i + 1})`,
    ).join(", ");
    expect(
      await screen.findByText(
        `'Input' matches more than one input entry on module ${slave.name}: ` +
          `${addresses}. Pick an entry.`,
      ),
    ).toBeTruthy();
    expect(screen.queryByText("Data type")).toBeNull();
  });

  it("should turn an unresolved channel into an entry when one is picked", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [createUnresolvedReadChannel(slave.key, "Input")],
    });
    fireEvent.click(await screen.findByRole("option", { name: /Input/ }));
    fireEvent.click(await screen.findByText("Select entry"));
    fireEvent.click(await screen.findByRole("option", { name: /Channel 3 › Input/ }));
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      const [ch] = saved.config.channels;
      expect(ch).toMatchObject({ type: "entry", index: 0x6020, subIndex: 1 });
      expect("pdo" in ch).toBe(false);
    });
    expect(await screen.findByText("Data type")).toBeTruthy();
  });

  it("should title a channel by its address when its slave lacks the entry", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, {
          ...STATUS_ENTRY,
          subIndex: 2,
        }),
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:02/ }));
    await waitFor(() => expect(screen.getAllByText("0x6000:02")).toHaveLength(2));
    expect(screen.queryByText(/· 0x6000:02/)).toBeNull();
  });

  it("should ask for a slave when the picker opens with none selected", async () => {
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createReadChannel([])],
    });
    fireEvent.click(await screen.findByRole("option", { name: /No entry/ }));
    fireEvent.click(await screen.findByText("Select entry"));
    expect(await screen.findByText("Select a device first.")).toBeTruthy();
  });

  it("should ask for a scan when the slave has no input entries", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: createPDOs().outputs },
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [{ ...EtherCAT.Task.createReadChannel([]), device: slave.key }],
    });
    fireEvent.click(await screen.findByRole("option", { name: /No entry/ }));
    fireEvent.click(await screen.findByText("Select entry"));
    expect(
      await screen.findByText(
        "This device has no input entries. Scan the network again.",
      ),
    ).toBeTruthy();
  });

  describe("a slave whose inputs only DewesoftX reads", () => {
    const renderChannel = async (shared: boolean) => {
      const slave = await createRackSlave(testRack.key, {
        identifier: createIdentifier(),
        pdos: { inputs: [STRAIN_SAMPLE_ENTRY], outputs: [] },
        settings: createDewesoftXSettings(shared),
      });
      await createReachedStatus(client, slave);
      await renderRead({
        ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
        channels: [{ ...EtherCAT.Task.createReadChannel([]), device: slave.key }],
      });
      fireEvent.click(await screen.findByRole("option", { name: /No entry/ }));
    };

    it("should show the setup note and the switch to Synnax in the task", async () => {
      await renderChannel(true);
      expect(
        await screen.findByText("Only DewesoftX can use this device"),
      ).toBeTruthy();
      expect(
        await screen.findByRole("button", { name: "Switch to Synnax" }),
      ).toBeTruthy();
    });

    it("should say who sets up the slave in an empty picker", async () => {
      await renderChannel(false);
      fireEvent.click(await screen.findByText("Select entry"));
      expect(
        await screen.findByText("Only DewesoftX can use this device."),
      ).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Switch to Synnax" })).toBeNull();
    });
  });

  it("should add a channel for every unused input of a slave from the context menu", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: THREE_INPUTS, outputs: [] },
    });
    const { draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, THREE_INPUTS[0]),
          name: "engine.fuel",
        },
      ],
    });
    fireEvent.contextMenu(await screen.findByRole("option", { name: /0x6000:01/ }));
    fireEvent.click(await screen.findByText(`Add every input of ${slave.name}`));
    await waitFor(() =>
      expect(screen.getByRole("option", { name: /0x6000:02/ })).toBeTruthy(),
    );
    expect(screen.getByRole("option", { name: /0x6000:03/ })).toBeTruthy();
    expect(screen.getAllByRole("option", { name: /0x6000:01/ })).toHaveLength(1);
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.READ_SCHEMAS,
      });
      expect(config.channels.map(({ name }) => name)).toEqual([
        "engine.fuel",
        "engine.",
        "engine.",
      ]);
    });
    fireEvent.contextMenu(screen.getByRole("option", { name: /0x6000:01/ }));
    await screen.findByText("Duplicate");
    expect(screen.queryByText(/Add every input/)).toBeNull();
  });

  it("should not offer every input of a slave when more than one channel is selected", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: THREE_INPUTS, outputs: [] },
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: THREE_INPUTS.slice(0, 2).map((e) =>
        EtherCAT.Task.createEntryReadChannel(slave.key, e),
      ),
    });
    const first = await screen.findByRole("option", { name: /0x6000:01/ });
    const second = screen.getByRole("option", { name: /0x6000:02/ });
    fireEvent.contextMenu(first);
    expect(await screen.findByText(`Add every input of ${slave.name}`)).toBeTruthy();
    fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" });
    fireEvent.keyUp(document.body, { key: "Escape", code: "Escape" });
    await waitFor(() => expect(screen.queryByText("Duplicate")).toBeNull());
    fireEvent.click(first);
    fireEvent.keyDown(window, { key: "Control", code: "ControlLeft", ctrlKey: true });
    fireEvent.click(second, { ctrlKey: true });
    fireEvent.keyUp(window, { key: "Control", code: "ControlLeft" });
    await waitFor(() => {
      expect(first.getAttribute("aria-selected")).toBe("true");
      expect(second.getAttribute("aria-selected")).toBe("true");
    });
    fireEvent.contextMenu(second);
    await screen.findByText("Duplicate");
    expect(screen.queryByText(/Add every input/)).toBeNull();
  });

  it("should add every input of an unresolved channel's slave from the context menu", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [createUnresolvedReadChannel(slave.key, "Input")],
    });
    fireEvent.contextMenu(await screen.findByRole("option", { name: /Input/ }));
    fireEvent.click(await screen.findByText(`Add every input of ${slave.name}`));
    await waitFor(() =>
      expect(screen.getByRole("option", { name: /0x6000:01/ })).toBeTruthy(),
    );
    expect(screen.getByRole("option", { name: /0x6070:01/ })).toBeTruthy();
  });

  it("should create data channels and save the task", async () => {
    const identifier = createIdentifier();
    const namedChannel = uniqueName("ecat_named");
    const second = { ...STATUS_ENTRY, name: "Counter", subIndex: 2 };
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: { inputs: [STATUS_ENTRY, second], outputs: [] },
    });
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, second),
          name: namedChannel,
        },
      ],
    });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(created.type).toBe(EtherCAT.Task.READ_TYPE);
    expect(created.rack).toBe(testRack.key);
    const [status, named] = created.config.channels;
    expect(status.channel).not.toBe(0);
    expect(named.channel).not.toBe(0);

    const statusChannel = await client.channels.retrieve(status.channel);
    expect(statusChannel.name).toBe(`${identifier}_Status`);
    expect(statusChannel.dataType.toString()).toBe("uint16");
    const namedRetrieved = await client.channels.retrieve(named.channel);
    expect(namedRetrieved.name).toBe(namedChannel);
  });

  it("should create one channel for each of eight entries that share a name", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { identifier } = slave;
    const { inputs } = createRepeatedNamePDOs();
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: inputs.map((e) => EtherCAT.Task.createEntryReadChannel(slave.key, e)),
    });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    const keys = created.config.channels.map(({ channel }) => channel);
    expect(new Set(keys).size).toBe(8);
    const channels = await client.channels.retrieve(keys);
    expect(channels.map(({ name }) => name).sort()).toEqual(
      inputs.map((_, i) => `${identifier}_Channel_${i + 1}_Input`).sort(),
    );
  });

  it("should name the entry of a channel whose name the Core refuses", async () => {
    const speed = { ...STATUS_ENTRY, name: "Speed", index: 0x6001 };
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [speed, STATUS_ENTRY], outputs: [] },
    });
    const { container } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, speed),
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
          name: "tank..pressure",
        },
      ],
    });
    await clickFailedDeploy(container);
    await expectNameError(
      "pressure",
      /^Status 0x6000:01 name: a folder in 'tank\.\.' has no name/i,
    );
  });

  it("should show why a channel that shares an entry cannot run, and mark the entry in use", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { inputs } = createRepeatedNamePDOs();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, inputs[3]),
        EtherCAT.Task.createEntryReadChannel(slave.key, inputs[3]),
      ],
    });
    fireEvent.click((await screen.findAllByRole("option", { name: /0x6030:01/ }))[0]);
    expect(
      await screen.findByText(
        `More than one channel uses entry 0x6030:01 on module ${slave.name}. Pick a ` +
          "different entry for one of them.",
      ),
    ).toBeTruthy();
    fireEvent.click(await screen.findByRole("button", { name: /^Entry/ }));
    expect(
      await screen.findByRole("option", {
        name: /Channel 4 › Input.*0x6030:01 \(in use\)/,
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole("option", { name: /Channel 1 › Input.*0x6000:01$/ }),
    ).toBeTruthy();
  });

  describe("a slave with the serial number of another device", () => {
    const createIdentity = () => ({
      vendorId: 0xde,
      productCode: 0x5,
      serial: Math.floor(Math.random() * 2 ** 31) + 1,
    });

    // The connected slave sorts first, so a problem of the pair names it first.
    const createPair = async () => {
      const identity = createIdentity();
      const ownRack = await createRack();
      const name = uniqueName("slave");
      const stale = await createRackSlave(ownRack.key, {
        ...identity,
        name: `${name} b`,
        identifier: createIdentifier(),
        pdos: createPDOs(),
      });
      const connected = await createRackSlave(ownRack.key, {
        ...identity,
        name: `${name} a`,
        identifier: createIdentifier(),
        pdos: createPDOs(),
      });
      await createReachedStatus(client, connected);
      return { stale, connected, serial: identity.serial };
    };

    it("should name the device that is not connected", async () => {
      const { stale, connected, serial } = await createPair();
      await renderRead({
        ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
        channels: [EtherCAT.Task.createEntryReadChannel(stale.key, STATUS_ENTRY)],
      });
      const option = await screen.findByRole("option", { name: /0x6000:01/ });
      await waitFor(() => expect(getChannelItemStatus(option)).toBe("error"));
      fireEvent.click(option);
      expect(
        await screen.findByText(
          `Modules ${connected.name} and ${stale.name} have the same serial number ` +
            `${serial}. Delete ${stale.name}, which is not connected.`,
        ),
      ).toBeTruthy();
    });

    it("should report no device with the serial number on another bus", async () => {
      const identity = createIdentity();
      const onEth0 = await createRackSlave(testRack.key, {
        ...identity,
        identifier: createIdentifier(),
        pdos: createPDOs(),
      });
      const onEth1 = await createBusSlave(
        client,
        await createMaster(client, testRack.key),
        {
          ...identity,
          pdos: createPDOs(),
        },
      );
      await renderRead({
        ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
        channels: [
          EtherCAT.Task.createEntryReadChannel(onEth0.key, STATUS_ENTRY),
          EtherCAT.Task.createEntryReadChannel(onEth1.key, STATUS_ENTRY),
        ],
      });
      expect(
        await screen.findByText(
          "All modules must be on the same network. Pick modules on one network.",
        ),
      ).toBeTruthy();
      const options = screen.getAllByRole("option", { name: /0x6000:01/ });
      options.forEach((o) => expect(getChannelItemStatus(o)).toBeUndefined());
    });
  });

  it("should show why a channel on an entry the slave does not have cannot run", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    // The address of an entry picked on another slave before the slave was switched.
    const { inputs } = createRepeatedNamePDOs();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, inputs[3])],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    expect(
      await screen.findByText(
        `Module ${slave.name} has no input entry at 0x6030:01. Pick an entry.`,
      ),
    ).toBeTruthy();
  });

  it("should save one value for each setting of each input that a channel reads", async () => {
    const slave = await createStrainSlave();
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY),
        EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_SAMPLE_ENTRY),
      ],
      startupParameters: [
        {
          key: "held",
          device: slave.key,
          parameters: [
            { ...EXCITATION, value: 5 },
            { ...MEASUREMENT, value: 6 },
          ],
        },
      ],
    });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(created.config.startupParameters).toEqual([
      {
        key: "held",
        device: slave.key,
        parameters: [
          { ...MEASUREMENT, value: 6 },
          { ...RANGE, value: 0 },
          { ...EXCITATION, value: 5 },
        ],
      },
    ]);
  });

  it("should keep the setup of the card for a task that sets no values", async () => {
    const card: Record<number, number> = { 1: 6, 3: 2, 0x1c: 5 };
    const description = createSettingsDescription();
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY], outputs: [] },
      settings: {
        ...description,
        channels: description.channels.map((ch) => ({
          ...ch,
          settings: ch.settings.map((f) => ({ ...f, value: card[f.subIndex] })),
        })),
      },
    });
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(created.config.startupParameters).toEqual([
      {
        key: expect.any(String),
        device: slave.key,
        parameters: [
          { ...MEASUREMENT, value: 6 },
          { ...RANGE, value: 2 },
          { ...EXCITATION, value: 5 },
        ],
      },
    ]);
  });

  it("should save no settings for a slave that DewesoftX sets up", async () => {
    const slave = await createSharedSlave();
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
      startupParameters: [
        { key: "held", device: slave.key, parameters: [{ ...MEASUREMENT, value: 0 }] },
      ],
    });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(created.config.startupParameters).toEqual([]);
  });

  it("should leave out the settings of an input that only a disabled channel reads", async () => {
    const slave = await createStrainSlave();
    const other = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(other.key, createPDOs().inputs[0]),
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY),
          disabled: true,
        },
      ],
      startupParameters: [
        { key: "held", device: slave.key, parameters: [{ ...MEASUREMENT, value: 6 }] },
      ],
    });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(created.config.startupParameters).toEqual([]);
  });

  it("should mark in the list a channel whose setting breaks a rule of the catalog", async () => {
    const slave = await createStrainSlave();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
      startupParameters: [
        { key: "held", device: slave.key, parameters: [{ ...MEASUREMENT, value: 6 }] },
      ],
    });
    const option = await screen.findByRole("option", { name: /0x6030:01/ });
    await waitFor(() =>
      expect(option.classList.contains("lyra--status-error")).toBe(true),
    );
  });

  it("should show why a channel whose setting breaks a rule of the catalog cannot run", async () => {
    const slave = await createStrainSlave();
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
      startupParameters: [
        { key: "held", device: slave.key, parameters: [{ ...MEASUREMENT, value: 6 }] },
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    expect(
      await screen.findByText(
        `Entry 0x6030:01 on module ${slave.name}: A bridge needs an excitation ` +
          "voltage above 0 V.",
      ),
    ).toBeTruthy();
  });

  it("should configure a task whose unresolved channel is disabled", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { inputs } = createRepeatedNamePDOs();
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createEntryReadChannel(slave.key, inputs[0]),
        createUnresolvedReadChannel(slave.key, "Input", { disabled: true }),
      ],
    });
    const created = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    const [bound, disabled] = created.config.channels;
    expect(bound.channel).not.toBe(0);
    expect(disabled).toMatchObject({ type: "unresolved", pdo: "Input", channel: 0 });
  });

  it("should show that a new task has no device only after a start", async () => {
    const { container } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createReadChannel([])],
    });
    // The channel list opens as a drawer only in a form narrower than 560px.
    const box = container.firstElementChild;
    assert(box instanceof HTMLElement);
    box.style.width = "400px";
    const option = await screen.findByRole("option", { name: /No entry/ });
    expect(option.classList.contains("lyra--status-error")).toBe(false);
    await waitFor(() =>
      expect(screen.queryByRole("button", { expanded: true })).toBeNull(),
    );
    await clickDeploy(container);
    await waitFor(() =>
      expect(option.classList.contains("lyra--status-error")).toBe(true),
    );
    expect(await screen.findByText("Device is required")).toBeTruthy();
    expect(await screen.findByRole("button", { expanded: true })).toBeTruthy();
  });

  it("should select a channel with no device when a start finds it", async () => {
    const slave = await createStrainSlave();
    const { container } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        EtherCAT.Task.createReadChannel([]),
        EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY),
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6030:01/ }));
    await clickDeploy(container);
    const [empty] = screen
      .getAllByRole("option")
      .filter((o) => !/0x6030:01/.test(o.textContent));
    await waitFor(() => expect(empty.getAttribute("aria-selected")).toBe("true"));
    expect(empty.classList.contains("lyra--status-error")).toBe(true);
    expect(await screen.findByText("Device is required")).toBeTruthy();
  });

  it("should show a missing entry and device together after a start", async () => {
    const slave = await createStrainSlave();
    const { container } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        { ...EtherCAT.Task.createReadChannel([]), device: slave.key },
        EtherCAT.Task.createReadChannel([]),
      ],
    });
    const options = await screen.findAllByRole("option", { name: /No entry/ });
    expect(options).toHaveLength(2);
    await clickDeploy(container);
    await waitFor(() =>
      expect(options.map((o) => o.classList.contains("lyra--status-error"))).toEqual([
        true,
        true,
      ]),
    );
    fireEvent.click(options[0]);
    expect(await screen.findByText("Entry is required")).toBeTruthy();
    fireEvent.click(options[1]);
    expect(await screen.findByText("Device is required")).toBeTruthy();
  });

  it("should show why a disabled channel with no device stops a start", async () => {
    const slave = await createStrainSlave();
    const { container } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        { ...EtherCAT.Task.createReadChannel([]), disabled: true },
        EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY),
      ],
    });
    await clickDeploy(container);
    expect(await screen.findByText("Device is required")).toBeTruthy();
  });

  describe("a slave that is not configured", () => {
    const renderUnconfigured = async (): Promise<string> => {
      const slave = await createRackSlave(testRack.key, {
        identifier: "",
        pdos: createPDOs(),
      });
      await renderRead({
        ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
        channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY)],
      });
      return slave.name;
    };

    it("should show why its channel cannot run", async () => {
      const name = await renderUnconfigured();
      expect(
        await screen.findByText(
          `${name} is not configured. Configure it to start the task.`,
        ),
      ).toBeTruthy();
    });

    it("should not name its channel without an identifier", async () => {
      await renderUnconfigured();
      // The entry name shows once the channel loads the slave.
      expect(await screen.findAllByText("Status")).not.toHaveLength(0);
      expect(screen.queryByText("_Status")).toBeNull();
    });
  });

  it("should show that an added channel has no entry only after a start", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY)],
    });
    // The footer shows once the form loads the slaves that its checks read.
    await screen.findByText(/^Start creates /);
    fireEvent.click(getAddChannelButton());
    const added = await screen.findByRole("option", { name: /No entry/ });
    expect(
      screen
        .getAllByRole("option")
        .map((o) => o.classList.contains("lyra--status-error")),
    ).toEqual([false, false]);
    await clickDeploy(container);
    await waitFor(() =>
      expect(added.classList.contains("lyra--status-error")).toBe(true),
    );
    expect(await screen.findByText("Entry is required")).toBeTruthy();
  });

  it("should give a calibrated entry a float64 channel", async () => {
    const slave = await createCalibratedSlave();
    const deployed = await deployRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY),
          calibrated: true,
        },
      ],
    });
    const created = await client.channels.retrieve(deployed.config.channels[0].channel);
    expect(created.dataType.toString()).toBe("float64");
  });

  it("should keep the raw data type of an uncalibrated channel on a calibrated entry", async () => {
    const slave = await createCalibratedSlave();
    const deployed = await deployRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_ENTRY)],
    });
    const created = await client.channels.retrieve(deployed.config.channels[0].channel);
    expect(created.dataType.toString()).toBe("int32");
  });

  it("should give a scaled entry a float64 channel with a name of its own", async () => {
    const identifier = createIdentifier();
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    const { config } = await deployRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
          scale: SCALE.key,
        },
      ],
    });
    const scaled = await client.channels.retrieve(config.channels[0].channel);
    expect(scaled.name).toBe(`${identifier}_Status_scaled`);
    expect(scaled.dataType.toString()).toBe("float64");
  });

  it("should read into the channel that the user picks", async () => {
    const picked = await client.channels.create({
      name: uniqueName("ecat_pick"),
      dataType: "uint16",
    });
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY)],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:01/ }));
    await pickChannel(await findSectionSelect("Channel"), picked.name);
    const { config } = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(config.channels[0].channel).toBe(picked.key);
  });

  it("should keep a typed name for a scaled channel", async () => {
    const name = uniqueName("ecat_typed");
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, draft } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
          name,
          scale: SCALE.key,
        },
      ],
    });
    const deployed = await deployAndAwaitTask(
      client,
      container,
      draft.key,
      EtherCAT.Task.READ_SCHEMAS,
    );
    const scaled = await client.channels.retrieve(deployed.config.channels[0].channel);
    expect(scaled.name).toBe(name);
  });

  it.each([
    ["in DewesoftX mode", true, "In Configure, switch the module to Synnax"],
    ["switched but not restarted", false, "Restart the power of the module"],
  ])(
    "should show why a channel of an input that only DewesoftX reads cannot run on a slave %s",
    async (_, shared, step) => {
      const slave = await createRackSlave(testRack.key, {
        identifier: createIdentifier(),
        pdos: { inputs: [STRAIN_ENTRY, STRAIN_SAMPLE_ENTRY], outputs: [] },
        settings: createDewesoftXSettings(shared),
      });
      await renderRead({
        ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
        channels: [
          EtherCAT.Task.createEntryReadChannel(slave.key, STRAIN_SAMPLE_ENTRY),
        ],
      });
      fireEvent.click(await screen.findByRole("option", { name: /0x6040:01/ }));
      expect(
        await screen.findByText(
          `Entry 0x6040:01 on module ${slave.name} sends data that only DewesoftX ` +
            `reads. ${step}.`,
        ),
      ).toBeTruthy();
    },
  );

  it("should show why a channel whose data type does not fit its entry cannot run", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
          dataType: "float64",
        },
      ],
    });
    fireEvent.click(await screen.findByRole("option", { name: /0x6000:01/ }));
    expect(
      await screen.findByText(
        `Data type float64 does not fit entry 0x6000:01 on module ${slave.name}, ` +
          "which holds 16 bits. Pick a 2 byte number type.",
      ),
    ).toBeTruthy();
  });

  it("should mark the channel list when the task has no channels", async () => {
    const { container } = await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [],
    });
    await clickDeploy(container);
    expect(
      await screen.findByText("At least one enabled channel is required"),
    ).toBeTruthy();
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateRead,
      EtherCAT.Task.READ_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });

  it("should create the task from a slave with a channel for each input", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createRepeatedNamePDOs(),
    });
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateRead,
      EtherCAT.Task.READ_SCHEMAS,
      { deviceKey: slave.key },
    );
    const addresses = tsk.config.channels.map((ch) =>
      ch.type === "entry"
        ? { device: ch.device, index: ch.index, subIndex: ch.subIndex }
        : ch.type,
    );
    expect(addresses).toEqual(
      slave.pdos.inputs.map(({ index, subIndex }) => ({
        device: slave.key,
        index,
        subIndex,
      })),
    );
  });

  it("should create the task from a slave with a channel for each input of its catalog", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STATUS_ENTRY, STRAIN_ENTRY], outputs: [] },
      settings: createSettingsDescription(),
    });
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateRead,
      EtherCAT.Task.READ_SCHEMAS,
      { deviceKey: slave.key },
    );
    expect(
      tsk.config.channels.map((ch) => ch.type === "entry" && [ch.index, ch.subIndex]),
    ).toEqual([[STRAIN_ENTRY.index, STRAIN_ENTRY.subIndex]]);
  });

  it("should calibrate the inputs of a slave that the task starts from", async () => {
    const slave = await createCalibratedSlave();
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateRead,
      EtherCAT.Task.READ_SCHEMAS,
      { deviceKey: slave.key },
    );
    expect(
      tsk.config.channels.map((ch) => ch.type === "entry" && ch.calibrated),
    ).toEqual([true, false]);
  });

  it("should create the task from a slave in DewesoftX mode with no entry", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STATUS_ENTRY, STRAIN_SAMPLE_ENTRY], outputs: [] },
      settings: createDewesoftXSettings(true),
    });
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateRead,
      EtherCAT.Task.READ_SCHEMAS,
      { deviceKey: slave.key },
    );
    expect(tsk.config.channels.map(EtherCAT.Task.hasEntry)).toEqual([false]);
    expect(tsk.config.channels[0].device).toEqual(slave.key);
  });

  it("should create the task from a slave without inputs with one channel on it", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: createPDOs().outputs },
    });
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateRead,
      EtherCAT.Task.READ_SCHEMAS,
      { deviceKey: slave.key },
    );
    expect(tsk.config.channels).toHaveLength(1);
    expect(tsk.config.channels[0].device).toEqual(slave.key);
  });
});

describe("Read channel names", () => {
  const renderStatus = async (overrides: { disabled?: boolean } = {}) => {
    const identifier = createIdentifier();
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    await renderRead({
      ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
      channels: [
        {
          ...EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
          ...overrides,
        },
      ],
    });
    return await findChannelListItem(channel.escapeInvalidName(`${identifier}_Status`));
  };

  it("should show the name deploying gives a channel in the list", async () => {
    const item = await renderStatus();
    expect(within(item).getByRole("img", { name: "New channel" })).toBeTruthy();
  });

  it("should not mark a disabled channel as new", async () => {
    const item = await renderStatus({ disabled: true });
    expect(within(item).queryByRole("img", { name: "New channel" })).toBeNull();
  });
});

describe("Read channel usage", () => {
  const COUNTER = { ...STATUS_ENTRY, name: "Counter", subIndex: 2 };

  const createTwoEntrySlave = async () =>
    await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [STATUS_ENTRY, COUNTER], outputs: [] },
    });

  const createConfig = (slave: { key: string }, disabled = false) => ({
    ...EtherCAT.Task.READ_SCHEMAS.config.parse({}),
    channels: [
      EtherCAT.Task.createEntryReadChannel(slave.key, STATUS_ENTRY),
      { ...EtherCAT.Task.createEntryReadChannel(slave.key, COUNTER), disabled },
    ],
  });

  it("should count each channel that Start creates", async () => {
    const slave = await createTwoEntrySlave();
    await renderRead(createConfig(slave));
    expect(
      await screen.findByText(/^Start creates 2 channels, \d+ channels? in use\.$/),
    ).toBeTruthy();
  });

  // A late resize of the panes during a ResizeObserver loop fails the loop in WebKit.
  it("should keep the size of the channel panes when the counts load", async () => {
    const slave = await createTwoEntrySlave();
    let first: number | undefined;
    const observer = new MutationObserver(() => {
      const panes = document.querySelector(".console-panes");
      if (first == null && panes != null) first = panes.getBoundingClientRect().height;
    });
    observer.observe(document.body, { childList: true, subtree: true });
    try {
      await renderRead(createConfig(slave));
      await screen.findByText(/ in use\.$/);
    } finally {
      observer.disconnect();
    }
    const panes = document.querySelector(".console-panes");
    assert(panes != null);
    expect(panes.getBoundingClientRect().height).toBe(first);
  });

  it("should show no usage line for a task with no channels", async () => {
    const { container } = await renderRead(EtherCAT.Task.READ_SCHEMAS.config.parse({}));
    expect(container.querySelector(".console-ethercat-channel-usage__text")).toBeNull();
  });

  it("should leave a disabled channel out of the count", async () => {
    const slave = await createTwoEntrySlave();
    await renderRead(createConfig(slave, true));
    expect(
      await screen.findByText(/^Start creates 1 channel, \d+ channels? in use\.$/),
    ).toBeTruthy();
  });

  it("should count no channels once Start creates them", async () => {
    const slave = await createTwoEntrySlave();
    const { container, draft } = await renderRead(createConfig(slave));
    await screen.findByText(/^Start creates 2 channels,/);
    await deployAndAwaitTask(client, container, draft.key, EtherCAT.Task.READ_SCHEMAS);
    expect(
      await screen.findByText(/^Start creates no channels, \d+ channels? in use\.$/),
    ).toBeTruthy();
  });

  it("should create as many channels at Start as it counts", async () => {
    const slave = await createTwoEntrySlave();
    const { container, draft } = await renderRead(createConfig(slave, true));
    const creates = /^Start creates (\d+) channels?, /;
    const footer = await screen.findByText(creates);
    const counted = Number(creates.exec(footer.textContent ?? "")?.[1]);
    await deployAndAwaitTask(client, container, draft.key, EtherCAT.Task.READ_SCHEMAS);
    const created = await client.channels.retrieve({
      where: { name: { startsWith: slave.identifier } },
    });
    expect(created).toHaveLength(counted);
  });

  it("should leave out the channels in use for a user who cannot count them", async () => {
    const slave = await createTwoEntrySlave();
    const draft = await createDraft(client, createConfig(slave));
    const as = await createTestClientWithGrants(client, {
      retrieve: [
        task.TYPE_RESOURCE_ID,
        ethercat.slave.TYPE_RESOURCE_ID,
        rack.TYPE_RESOURCE_ID,
        panel.TYPE_RESOURCE_ID,
        project.TYPE_RESOURCE_ID,
        group.TYPE_RESOURCE_ID,
      ],
    });
    await renderTaskFormTab(EtherCAT.Task.FORMS[EtherCAT.Task.READ_TYPE], {
      client,
      as,
      taskKey: draft.key,
    });
    expect(await screen.findByText("Start creates 2 channels.")).toBeTruthy();
  });

  it("should show the count of the channels in use as it changes", async () => {
    const slave = await createTwoEntrySlave();
    await renderRead(createConfig(slave));
    const expectInUse = async () => {
      const count = await client.channels.countLimited();
      expect(screen.getByText(/ in use\.$/).textContent).toMatch(
        new RegExp(`, ${count} channels? in use\\.$`),
      );
    };
    await waitFor(expectInUse);
    await client.channels.create({
      name: uniqueName("ecat_counted"),
      dataType: "timestamp",
    });
    await waitFor(expectInUse);
  });
});
