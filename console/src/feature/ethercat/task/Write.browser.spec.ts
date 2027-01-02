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
  type ethercat,
  type rack,
  type Synnax,
  type task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeAll, describe, expect, it } from "vitest";
import type { z } from "zod";

import { EtherCAT } from "@/feature/ethercat";
import {
  CONTROL_ENTRY,
  createBusSlave,
  createDewesoftXSettings,
  createIdentifier,
  createMaster,
  createPDOs,
  createRackSlaveFactory,
  createRepeatedNamePDOs,
  createUnresolvedWriteChannel,
} from "@/feature/ethercat/testutil";
import {
  awaitEditableForm,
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
} from "@/platform/task/testutil";

const client = createTestClient();

const createRackSlave = createRackSlaveFactory(client);

await preloadForms(EtherCAT.Task.FORMS);

let testRack: rack.Rack;

beforeAll(async () => {
  testRack = await client.racks.create({ name: uniqueName("ecat_rack") });
});

// Drafts carry no key; the created row mints its own.
const ZERO_DRAFT: task.New<EtherCAT.Task.WriteSchemas> = {
  name: "EtherCAT write task",
  type: EtherCAT.Task.WRITE_TYPE,
  config: EtherCAT.Task.WRITE_SCHEMAS.config.parse({}),
};

const createDraft = async (
  client: Synnax,
  config: z.infer<EtherCAT.Task.WriteSchemas["config"]>,
) =>
  await client.tasks.create({ ...ZERO_DRAFT, config }, EtherCAT.Task.WRITE_SCHEMAS, {
    renameIfTaken: true,
  });

const writeConfig = (
  channels: EtherCAT.Task.WriteChannel[],
): z.infer<EtherCAT.Task.WriteSchemas["config"]> => ({
  ...EtherCAT.Task.WRITE_SCHEMAS.config.parse({}),
  channels,
});

// The form renders read-only until the update grant lands, and a preview field renders
// no input, so wait for it to become editable before querying fields.
const renderWrite = async (config: z.infer<EtherCAT.Task.WriteSchemas["config"]>) => {
  const draft = await createDraft(client, config);
  const rendered = await renderTaskFormTab(
    EtherCAT.Task.FORMS[EtherCAT.Task.WRITE_TYPE],
    { client, taskKey: draft.key },
  );
  await awaitEditableForm();
  return { ...rendered, draft };
};

// Deploys the rendered draft and waits for the Core to create its task.
const deployDraft = async (container: HTMLElement, draft: { key: string }) =>
  await deployAndAwaitTask(client, container, draft.key, EtherCAT.Task.WRITE_SCHEMAS);

describe("Write", () => {
  it("should render output channels with their port labels", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    await renderWrite(
      writeConfig([
        EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
        createUnresolvedWriteChannel(slave.key, "Output"),
      ]),
    );
    expect(await screen.findByRole("option", { name: /0x7000:01/ })).toBeTruthy();
    expect(screen.getByRole("option", { name: /^Output/ })).toBeTruthy();
  });

  it("should select a channel with no device when a start finds it", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container } = await renderWrite(
      writeConfig([
        EtherCAT.Task.createWriteChannel([]),
        EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
      ]),
    );
    fireEvent.click(await screen.findByRole("option", { name: /0x7000:01/ }));
    await clickDeploy(container);
    const [empty] = screen
      .getAllByRole("option")
      .filter((o) => !/0x7000:01/.test(o.textContent));
    await waitFor(() => expect(empty.getAttribute("aria-selected")).toBe("true"));
    expect(empty.classList.contains("lyra--status-error")).toBe(true);
    expect(await screen.findByText("Device is required")).toBeTruthy();
  });

  it("should name the entry of a channel whose name the Core refuses", async () => {
    const speed = { ...CONTROL_ENTRY, name: "Speed", index: 0x7001 };
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: [speed, CONTROL_ENTRY] },
    });
    const { container } = await renderWrite(
      writeConfig([
        EtherCAT.Task.createEntryWriteChannel(slave.key, speed),
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          cmdChannelName: "tank..pressure",
        },
      ]),
    );
    await clickFailedDeploy(container);
    await expectNameError(
      "pressure",
      /^Control 0x7000:01 command name: a folder in 'tank\.\.' has no name/i,
    );
  });

  it("should not name the channels of a slave without an identifier", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: "",
      pdos: createPDOs(),
    });
    await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    // The entry name shows once the channel loads the slave.
    expect(await screen.findAllByText("Control")).not.toHaveLength(0);
    expect(screen.queryByText("_Control_cmd")).toBeNull();
  });

  it("should label a selected output channel by its PDO and entry names", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { outputs } = createRepeatedNamePDOs();
    await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, outputs[3])]),
    );
    fireEvent.click(await screen.findByRole("option", { name: /0x7030:01/ }));
    expect(await screen.findByText("Channel 4 › Output · 0x7030:01")).toBeTruthy();
    expect(screen.getByText("Channel 4 › Output")).toBeTruthy();
  });

  it("should create command and state channels for each of eight entries that share a name", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { identifier } = slave;
    const { outputs } = createRepeatedNamePDOs();
    const { container, draft } = await renderWrite(
      writeConfig(
        outputs.map((e) => EtherCAT.Task.createEntryWriteChannel(slave.key, e)),
      ),
    );
    const created = await deployDraft(container, draft);
    const cmdKeys = created.config.channels.map(({ cmdChannel }) => cmdChannel);
    const stateKeys = created.config.channels.map(({ stateChannel }) => stateChannel);
    expect(new Set([...cmdKeys, ...stateKeys]).size).toBe(16);
    const cmds = await client.channels.retrieve(cmdKeys);
    expect(cmds.map(({ name }) => name).sort()).toEqual(
      outputs.map((_, i) => `${identifier}_Channel_${i + 1}_Output_cmd`).sort(),
    );
  });

  it("should show why an unresolved output channel cannot run", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    await renderWrite(writeConfig([createUnresolvedWriteChannel(slave.key, "Output")]));
    fireEvent.click(await screen.findByRole("option", { name: /Output/ }));
    expect(
      await screen.findByText(
        /^'Output' matches more than one output entry on module .+\. Pick an entry\.$/,
      ),
    ).toBeTruthy();
  });

  it("should mark in the list each channel that shares an entry", async () => {
    const slave = await createRackSlave(testRack.key, {
      pdos: createRepeatedNamePDOs(),
    });
    const { outputs } = createRepeatedNamePDOs();
    await renderWrite(
      writeConfig([
        EtherCAT.Task.createEntryWriteChannel(slave.key, outputs[3]),
        EtherCAT.Task.createEntryWriteChannel(slave.key, outputs[3]),
        EtherCAT.Task.createEntryWriteChannel(slave.key, outputs[0]),
      ]),
    );
    const shared = await screen.findAllByRole("option", { name: /0x7030:01/ });
    await waitFor(() =>
      expect(shared.map((o) => o.classList.contains("lyra--status-error"))).toEqual([
        true,
        true,
      ]),
    );
    const alone = screen.getByRole("option", { name: /0x7000:01/ });
    expect(alone.classList.contains("lyra--status-error")).toBe(false);
  });

  it("should show that an added channel has no entry only after a start", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container } = await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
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

  it("should add a channel for every unused output of a slave from the context menu", async () => {
    const setpoint: ethercat.slave.OutputEntry = {
      pdoIndex: 0x1600,
      name: "Setpoint",
      index: 0x7000,
      subIndex: 2,
      bitLength: 16,
      dataType: "int16",
    };
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: [CONTROL_ENTRY, setpoint] },
    });
    await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    fireEvent.contextMenu(await screen.findByRole("option", { name: /0x7000:01/ }));
    fireEvent.click(await screen.findByText(`Add every output of ${slave.name}`));
    await waitFor(() =>
      expect(screen.getByRole("option", { name: /0x7000:02/ })).toBeTruthy(),
    );
    expect(screen.getAllByRole("option", { name: /0x7000:01/ })).toHaveLength(1);
  });

  it("should create command and state channels and save the task", async () => {
    const identifier = createIdentifier();
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    const { container, draft } = await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    const created = await deployDraft(container, draft);
    expect(created.type).toBe(EtherCAT.Task.WRITE_TYPE);
    expect(created.rack).toBe(testRack.key);
    const [ch] = created.config.channels;
    expect(ch.cmdChannel).not.toBe(0);
    expect(ch.stateChannel).not.toBe(0);

    const cmd = await client.channels.retrieve(ch.cmdChannel);
    expect(cmd.name).toBe(`${identifier}_Control_cmd`);
    expect(cmd.dataType.toString()).toBe("uint16");
    const state = await client.channels.retrieve(ch.stateChannel);
    expect(state.name).toBe(`${identifier}_Control_state`);
  });

  it("should save the stop value typed for a selected channel", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { draft } = await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    fireEvent.click(await screen.findByRole("option", { name: /0x7000:01/ }));
    const stopValue = await screen.findByLabelText("Stop value");
    fireEvent.change(stopValue, { target: { value: "5" } });
    fireEvent.blur(stopValue);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: draft.key,
        schemas: EtherCAT.Task.WRITE_SCHEMAS,
      });
      expect(saved.config.channels[0]).toMatchObject({ stopValue: 5 });
    });
  });

  it("should command and report on the channels that the user picks", async () => {
    const [cmd, state] = await client.channels.create([
      { name: uniqueName("ecat_pick_cmd"), dataType: "uint16" },
      { name: uniqueName("ecat_pick_state"), dataType: "uint16" },
    ]);
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, draft } = await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    fireEvent.click(await screen.findByRole("option", { name: /0x7000:01/ }));
    await pickChannel(await findSectionSelect("Command channel"), cmd.name);
    await pickChannel(await findSectionSelect("State channel"), state.name);
    const { config } = await deployDraft(container, draft);
    expect(config.channels[0]).toMatchObject({
      cmdChannel: cmd.key,
      stateChannel: state.key,
    });
  });

  it("should honor custom command and state channel names", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const cmdName = uniqueName("ecat_cmd");
    const stateName = uniqueName("ecat_state");
    const { container, draft } = await renderWrite(
      writeConfig([
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          cmdChannelName: cmdName,
          stateChannelName: stateName,
        },
      ]),
    );
    const created = await deployDraft(container, draft);
    const [ch] = created.config.channels;
    const cmd = await client.channels.retrieve(ch.cmdChannel);
    expect(cmd.name).toBe(cmdName);
    const state = await client.channels.retrieve(ch.stateChannel);
    expect(state.name).toBe(stateName);
  });

  // A custom command name is not reused by name, so it fails on the name it holds.

  it("should show that the slaves of the task are on different networks", async () => {
    const slaveA = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const slaveB = await createBusSlave(
      client,
      await createMaster(client, testRack.key),
      {
        pdos: createPDOs(),
      },
    );
    await renderWrite(
      writeConfig([
        EtherCAT.Task.createEntryWriteChannel(slaveA.key, CONTROL_ENTRY),
        EtherCAT.Task.createEntryWriteChannel(slaveB.key, CONTROL_ENTRY),
      ]),
    );
    expect(
      await screen.findByText(
        "All modules must be on the same network. Pick modules on one network.",
      ),
    ).toBeTruthy();
  });

  it("should mark only the enabled channels on a slave that DewesoftX sets up", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: [CONTROL_ENTRY] },
      settings: createDewesoftXSettings(true),
    });
    await renderWrite(
      writeConfig([
        EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          disabled: true,
        },
      ]),
    );
    const [enabled, disabled] = await screen.findAllByRole("option", {
      name: /0x7000:01/,
    });
    await waitFor(() => expect(getChannelItemStatus(enabled)).toBe("warning"));
    expect(getChannelItemStatus(disabled)).toBeUndefined();
  });

  it("should create the task with one channel", async () => {
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateWrite,
      EtherCAT.Task.WRITE_SCHEMAS,
    );
    expect(tsk.config.channels).toHaveLength(1);
  });

  it("should create the task from a slave with a channel for each output", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const tsk = await createWithHook(
      EtherCAT.Task.useCreateWrite,
      EtherCAT.Task.WRITE_SCHEMAS,
      { deviceKey: slave.key },
    );
    const addresses = tsk.config.channels.map((ch) =>
      ch.type === "entry"
        ? { device: ch.device, index: ch.index, subIndex: ch.subIndex }
        : ch.type,
    );
    expect(addresses).toEqual(
      slave.pdos.outputs.map(({ index, subIndex }) => ({
        device: slave.key,
        index,
        subIndex,
      })),
    );
  });
});

describe("Write channel names", () => {
  it("should show the names deploying gives the command and state channels", async () => {
    const identifier = createIdentifier();
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    const base = channel.escapeInvalidName(`${identifier}_Control`);
    const item = await findChannelListItem(`${base}_cmd`);
    expect(within(item).getByText(`${base}_state`)).toBeTruthy();
  });
});

describe("Write channel usage", () => {
  it("should count the command channel and the state channel", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    expect(
      await screen.findByText(/^Start creates 2 channels, \d+ channels? in use\.$/),
    ).toBeTruthy();
  });

  it("should count only the state channel of an output that has a command", async () => {
    const command = await client.channels.create({
      name: uniqueName("ecat_cmd"),
      dataType: "uint16",
    });
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    await renderWrite(
      writeConfig([
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          cmdChannel: command.key,
        },
      ]),
    );
    expect(
      await screen.findByText(/^Start creates 1 channel, \d+ channels? in use\.$/),
    ).toBeTruthy();
  });

  it("should create as many channels at Start as it counts", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, draft } = await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    const creates = /^Start creates (\d+) channels?, /;
    const footer = await screen.findByText(creates);
    const counted = Number(creates.exec(footer.textContent ?? "")?.[1]);
    await deployAndAwaitTask(client, container, draft.key, EtherCAT.Task.WRITE_SCHEMAS);
    const created = await client.channels.retrieve({
      where: { name: { startsWith: slave.identifier } },
    });
    expect(created).toHaveLength(counted);
  });
});
