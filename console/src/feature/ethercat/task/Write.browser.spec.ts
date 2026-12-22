// Copyright 2026 Synnax Labs, Inc.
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
import type { Status } from "@synnaxlabs/lyra/status";
import { deep, TimeStamp, unique } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import type { z } from "zod";

import { EtherCAT } from "@/feature/ethercat";
import {
  CONTROL_ENTRY,
  createBusSlave,
  createDewesoftXSettings,
  createIdentifier,
  createMaster,
  createPDOs,
  createRepeatedNamePDOs,
  createUnresolvedWriteChannel,
} from "@/feature/ethercat/testutil";
import {
  awaitEditableForm,
  clickDeploy,
  clickFailedDeploy,
  createWithHook,
  deployAndAwaitTask,
  findChannelListItem,
  getAddChannelButton,
  getChannelItemStatus,
  preloadForms,
  renderTaskFormTab,
} from "@/platform/task/testutil";

const client = createTestClient();

const masters = new Map<rack.Key, Promise<ethercat.master.Master>>();

/** Creates a slave at the end of the bus of the one master of the rack. */
const createRackSlave = async (
  rackKey: rack.Key,
  overrides: Partial<ethercat.slave.New> = {},
): Promise<ethercat.slave.Slave> => {
  let master = masters.get(rackKey);
  if (master == null) {
    master = createMaster(client, rackKey);
    masters.set(rackKey, master);
  }
  return await createBusSlave(client, await master, overrides);
};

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
) => await client.tasks.create({ ...ZERO_DRAFT, config }, EtherCAT.Task.WRITE_SCHEMAS);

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
  const statuses: Status.NotificationSpec[] = [];
  const rendered = await renderTaskFormTab(
    EtherCAT.Task.FORMS[EtherCAT.Task.WRITE_TYPE],
    {
      client,
      taskKey: draft.key,
      onStatuses: (next) => {
        statuses.length = 0;
        statuses.push(...next);
      },
    },
  );
  await awaitEditableForm();
  return { ...rendered, draft, statuses };
};

const awaitStatus = async (
  statuses: Status.NotificationSpec[],
  pattern: RegExp,
): Promise<void> => {
  await waitFor(() => {
    const matched = statuses.some(
      (s) => pattern.test(s.description ?? "") || pattern.test(s.message),
    );
    expect(matched).toBe(true);
  });
};

// The Core refuses to delete a channel that a slave holds, so this drops the state
// bindings first, then deletes the state channels and their index.
const deleteStateIndex = async (slave: string, task: string) => {
  const deployed = await client.ethercat.slaves.retrieve({ key: slave });
  const cleared = deep.copy(deployed);
  for (const binding of cleared.writeBindings) delete binding.state;
  await client.tasks.delete(task);
  await client.ethercat.slaves.dispatch(
    slave,
    EtherCAT.Slave.diff(deployed, cleared, ["writeBindings"]),
  );
  const states = deployed.writeBindings.flatMap(({ state }) => state ?? []);
  const indexes = unique.unique(
    (await client.channels.retrieve(states)).map(({ index }) => index),
  );
  await client.channels.delete(states);
  await client.channels.delete(indexes);
};

// Deploys the rendered draft and waits for the Core to create its task.
const deployDraft = async (container: HTMLElement, draft: { key: string }) =>
  await deployAndAwaitTask(client, container, draft.key, EtherCAT.Task.WRITE_SCHEMAS);

// Fails each delete until the returned function runs, as a lost connection does, so the
// channels that a failed deploy made stay in the Core.
const failDeletes = (): (() => void) => {
  const spies = [
    vi
      .spyOn(client.channels, "delete")
      .mockRejectedValue(new Error("the connection is lost")),
    // The failed cleanup logs its error.
    vi.spyOn(console, "error").mockImplementation(() => {}),
  ];
  const restore = () => spies.forEach((spy) => spy.mockRestore());
  onTestFinished(restore);
  return restore;
};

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
    const updated = await client.ethercat.slaves.retrieve({ key: slave.key });
    outputs.forEach((e, i) =>
      expect(updated.writeBindings).toContainEqual({
        index: e.index,
        subIndex: 1,
        command: cmdKeys[i],
        state: stateKeys[i],
      }),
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

  it("should create command and state channels, update the slave, and save the task", async () => {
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
    const cmdIndex = await client.channels.retrieve(cmd.index);
    expect(cmdIndex.name).toBe(`${identifier}_Control_cmd_time`);
    expect(cmdIndex.isIndex).toBe(true);
    const state = await client.channels.retrieve(ch.stateChannel);
    expect(state.name).toBe(`${identifier}_Control_state`);

    const updated = await client.ethercat.slaves.retrieve({ key: slave.key });
    expect(updated.writeBindings).toEqual([
      { index: 0x7000, subIndex: 1, command: ch.cmdChannel, state: ch.stateChannel },
    ]);
    const stateIndex = await client.channels.retrieve(state.index);
    expect(stateIndex.name).toBe(`${identifier}_state_time`);
    expect(stateIndex.isIndex).toBe(true);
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

  it("should bind a new entry to the channel the device already maps", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const config = writeConfig([
      EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
    ]);
    const first = await renderWrite(config);
    const firstTask = await deployDraft(first.container, first.draft);
    first.unmount();
    const [bound] = firstTask.config.channels;
    const cmd = await client.channels.retrieve(bound.cmdChannel);
    const second = await renderWrite(config);
    await screen.findByText(cmd.name);
    await waitFor(async () => {
      const saved = await client.tasks.retrieve({
        key: second.draft.key,
        schemas: EtherCAT.Task.WRITE_SCHEMAS,
      });
      expect(saved.config.channels[0].cmdChannel).toBe(bound.cmdChannel);
      expect(saved.config.channels[0].stateChannel).toBe(bound.stateChannel);
    });
  });

  // A custom command name is not reused by name, so it fails on the name it holds.
  it("should keep a custom command channel when the state index is recreated", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const config = writeConfig([
      {
        ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
        cmdChannelName: uniqueName("ecat_cmd"),
      },
    ]);
    const first = await renderWrite(config);
    const firstTask = await deployDraft(first.container, first.draft);
    first.unmount();
    const [bound] = firstTask.config.channels;
    await deleteStateIndex(slave.key, firstTask.key);

    const second = await renderWrite(config);
    const secondTask = await deployDraft(second.container, second.draft);
    const [rebound] = secondTask.config.channels;
    expect(rebound.cmdChannel).toBe(bound.cmdChannel);
    expect(rebound.stateChannel).not.toBe(bound.stateChannel);
    expect(rebound.stateChannel).not.toBe(0);
  });

  const deploySlave = async (identifier: string) => {
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    const { container, draft, unmount } = await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    const deployed = await deployDraft(container, draft);
    unmount();
    const updated = await client.ethercat.slaves.retrieve({ key: slave.key });
    return { slave: updated, channel: deployed.config.channels[0], task: deployed.key };
  };

  // The Core refuses to delete a slave that a task uses.
  const deleteSlave = async (slave: string, task: string) => {
    await client.tasks.delete(task);
    await client.ethercat.slaves.delete(slave);
  };

  it("should reuse the channels of a deleted slave with the same identifier", async () => {
    const identifier = createIdentifier();
    const first = await deploySlave(identifier);
    await deleteSlave(first.slave.key, first.task);
    const second = await deploySlave(identifier);
    expect(second.channel.cmdChannel).toBe(first.channel.cmdChannel);
    expect(second.channel.stateChannel).toBe(first.channel.stateChannel);
  });

  it("should put a new state channel on the renamed state index", async () => {
    const valve = { ...CONTROL_ENTRY, name: "Valve", subIndex: 2 };
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: [CONTROL_ENTRY, valve] },
    });
    const control = EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY);
    const first = await renderWrite(writeConfig([control]));
    const firstTask = await deployDraft(first.container, first.draft);
    first.unmount();
    const [bound] = firstTask.config.channels;
    const { index } = await client.channels.retrieve(bound.stateChannel);
    await client.channels.rename(index, uniqueName("ecat_renamed_state_time"));
    await client.tasks.delete(firstTask.key);

    const second = await renderWrite(
      writeConfig([control, EtherCAT.Task.createEntryWriteChannel(slave.key, valve)]),
    );
    const secondTask = await deployDraft(second.container, second.draft);
    const [kept, added] = secondTask.config.channels;
    expect(kept.stateChannel).toBe(bound.stateChannel);
    expect((await client.channels.retrieve(added.stateChannel)).index).toBe(index);
  });

  it("should name the state index that is left when the state channels are gone", async () => {
    const identifier = createIdentifier();
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    const config = writeConfig([
      EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
    ]);
    const first = await renderWrite(config);
    const firstTask = await deployDraft(first.container, first.draft);
    first.unmount();
    const deployed = await client.ethercat.slaves.retrieve({ key: slave.key });
    const cleared = deep.copy(deployed);
    for (const binding of cleared.writeBindings) delete binding.state;
    await client.tasks.delete(firstTask.key);
    await client.ethercat.slaves.dispatch(
      slave.key,
      EtherCAT.Slave.diff(deployed, cleared, ["writeBindings"]),
    );
    const [{ stateChannel }] = firstTask.config.channels;
    const { index } = await client.channels.retrieve(stateChannel);
    await client.write(TimeStamp.now(), { [index]: [TimeStamp.now()] });
    await client.channels.delete(stateChannel);

    const { container, statuses } = await renderWrite(config);
    await clickDeploy(container);
    await awaitStatus(
      statuses,
      new RegExp(
        `A channel named ${identifier}_state_time already exists\\. Rename or ` +
          "delete it, or give the task a channel that it indexes, then deploy again\\.",
      ),
    );
    const updated = await client.ethercat.slaves.retrieve({ key: slave.key });
    expect(updated.writeBindings[0].state).toBeUndefined();
  });

  it("should reject a custom state name that a channel of another device holds", async () => {
    const index = await client.channels.create({
      name: uniqueName("ni_time"),
      dataType: "timestamp",
      isIndex: true,
    });
    const live = await client.channels.create({
      name: uniqueName("ni_do_0"),
      dataType: "uint16",
      index: index.key,
    });
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, statuses } = await renderWrite(
      writeConfig([
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          stateChannelName: live.name,
        },
      ]),
    );
    await clickDeploy(container);
    await awaitStatus(
      statuses,
      new RegExp(
        `A channel named ${live.name} already exists\\. Give the channel ` +
          "another name\\.",
      ),
    );
    const updated = await client.ethercat.slaves.retrieve({ key: slave.key });
    expect(updated.writeBindings.every(({ state }) => state == null)).toBe(true);
  });

  it("should reject a custom state name that the state index of the slave takes", async () => {
    const identifier = createIdentifier();
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    const { container, statuses } = await renderWrite(
      writeConfig([
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          stateChannelName: `${identifier}_state_time`,
        },
      ]),
    );
    await clickDeploy(container);
    await awaitStatus(
      statuses,
      new RegExp(
        `The task creates the time channel ${identifier}_state_time\\. Give the ` +
          "channel another name\\.",
      ),
    );
  });

  it("should write no command channel when a channel holds the state index name", async () => {
    const identifier = createIdentifier();
    const indexName = `${identifier}_state_time`;
    const held = await client.channels.create({
      name: indexName,
      dataType: "timestamp",
      isIndex: true,
    });
    await client.write(TimeStamp.now(), { [held.key]: [TimeStamp.now()] });
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    const cmdChannelName = uniqueName("ecat_cmd");
    const { container, statuses } = await renderWrite(
      writeConfig([
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          cmdChannelName,
        },
      ]),
    );
    await clickDeploy(container);
    await awaitStatus(
      statuses,
      new RegExp(`A channel named ${indexName} already exists\\. Rename or delete it`),
    );
    expect(
      await client.channels.retrieve({
        name: [cmdChannelName, `${cmdChannelName}_cmd_time`],
      }),
    ).toEqual([]);
    const updated = await client.ethercat.slaves.retrieve({ key: slave.key });
    expect(updated.writeBindings).toHaveLength(0);
  });

  it("should delete the new state index when the state channels fail", async () => {
    const identifier = createIdentifier();
    const second = { ...CONTROL_ENTRY, name: "Setpoint", subIndex: 2 };
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: { inputs: [], outputs: [CONTROL_ENTRY, second] },
    });
    const stateChannelName = uniqueName("ecat_state");
    const { container } = await renderWrite(
      writeConfig([
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          stateChannelName,
        },
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, second),
          stateChannelName,
        },
      ]),
    );
    await clickFailedDeploy(container);
    expect(await client.channels.retrieve({ name: [stateChannelName] })).toEqual([]);
    expect(
      await client.channels.retrieve({ name: [`${identifier}_state_time`] }),
    ).toEqual([]);
  });

  it("should count none of the channels that Start reuses from a deleted slave", async () => {
    const identifier = createIdentifier();
    const first = await deploySlave(identifier);
    await deleteSlave(first.slave.key, first.task);
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: createPDOs(),
    });
    await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    expect(
      await screen.findByText(/^Start creates no channels, \d+ channels? in use\.$/),
    ).toBeTruthy();
  });

  it("should reject a custom command name that a live slave's channel holds", async () => {
    const cmdChannelName = uniqueName("ecat_cmd");
    const renderSlave = async () => {
      const slave = await createRackSlave(testRack.key, {
        identifier: createIdentifier(),
        pdos: createPDOs(),
      });
      return await renderWrite(
        writeConfig([
          {
            ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
            cmdChannelName,
          },
        ]),
      );
    };
    const owner = await renderSlave();
    await deployDraft(owner.container, owner.draft);
    owner.unmount();
    const { container, statuses } = await renderSlave();
    await clickDeploy(container);
    await awaitStatus(
      statuses,
      new RegExp(
        `A channel named ${cmdChannelName} already exists\\. Give the channel ` +
          "another name\\.",
      ),
    );
  });

  it("should reject a default command name that a live slave's channel holds", async () => {
    const base = createIdentifier().slice(0, 10);
    const deploy = async (
      identifier: string,
      entry: ethercat.slave.OutputEntry,
      overrides: Partial<ethercat.EntryWriteChannel> = {},
    ) => {
      const slave = await createRackSlave(testRack.key, {
        identifier,
        pdos: { inputs: [], outputs: [entry] },
      });
      return await renderWrite(
        writeConfig([
          { ...EtherCAT.Task.createEntryWriteChannel(slave.key, entry), ...overrides },
        ]),
      );
    };
    const owner = await deploy(base, { ...CONTROL_ENTRY, name: "x Control" });
    await deployDraft(owner.container, owner.draft);
    owner.unmount();
    const { container, statuses } = await deploy(`${base}_x`, CONTROL_ENTRY, {
      stateChannelName: uniqueName("ecat_state"),
    });
    await clickDeploy(container);
    await awaitStatus(
      statuses,
      new RegExp(
        `A channel named ${base}_x_Control_cmd already exists\\. Give the channel ` +
          "another name\\.",
      ),
    );
  });

  it("should deploy after a failed deploy that created command indexes", async () => {
    const second = { ...CONTROL_ENTRY, name: "Second", index: 0x7010 };
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: [CONTROL_ENTRY, second] },
    });
    const cmdChannelName = uniqueName("ecat_cmd");
    const render = async (secondName: string) =>
      await renderWrite(
        writeConfig([
          {
            ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
            cmdChannelName,
          },
          {
            ...EtherCAT.Task.createEntryWriteChannel(slave.key, second),
            cmdChannelName: secondName,
          },
        ]),
      );
    // The second command takes the name of the index of the first, which the deploy
    // creates just before the commands.
    const failed = await render(`${cmdChannelName}_cmd_time`);
    await clickDeploy(failed.container);
    await awaitStatus(failed.statuses, /already exists/);
    failed.unmount();
    const { container, draft } = await render(uniqueName("ecat_cmd"));
    const deployed = await deployDraft(container, draft);
    const cmd = await client.channels.retrieve(deployed.config.channels[0].cmdChannel);
    expect(cmd.name).toBe(cmdChannelName);
  });

  it("should deploy after a failed state create in an earlier deploy", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: { inputs: [], outputs: [CONTROL_ENTRY] },
    });
    const cmdChannelName = uniqueName("ecat_cmd");
    const render = async (stateChannelName: string) =>
      await renderWrite(
        writeConfig([
          {
            ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
            cmdChannelName,
            stateChannelName,
          },
        ]),
      );
    // The state takes the name of the index of the command, which the deploy creates
    // just before the state.
    const failed = await render(`${cmdChannelName}_cmd_time`);
    await clickDeploy(failed.container);
    await awaitStatus(failed.statuses, /already exists/);
    failed.unmount();
    const { container, draft } = await render(uniqueName("ecat_state"));
    const deployed = await deployDraft(container, draft);
    const cmd = await client.channels.retrieve(deployed.config.channels[0].cmdChannel);
    expect(cmd.name).toBe(cmdChannelName);
  });

  it("should deploy after a lost connection left the new indexes", async () => {
    const identifier = createIdentifier();
    const second = { ...CONTROL_ENTRY, name: "Second", index: 0x7010 };
    const slave = await createRackSlave(testRack.key, {
      identifier,
      pdos: { inputs: [], outputs: [CONTROL_ENTRY, second] },
    });
    const cmdChannelName = uniqueName("ecat_cmd");
    const render = async (secondName: string) =>
      await renderWrite(
        writeConfig([
          {
            ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
            cmdChannelName,
          },
          {
            ...EtherCAT.Task.createEntryWriteChannel(slave.key, second),
            cmdChannelName: secondName,
          },
        ]),
      );
    const reconnect = failDeletes();
    const failed = await render(`${cmdChannelName}_cmd_time`);
    await clickDeploy(failed.container);
    await awaitStatus(failed.statuses, /already exists/);
    failed.unmount();
    reconnect();
    const names = [`${cmdChannelName}_cmd_time`, `${identifier}_state_time`];
    const left = await client.channels.retrieve({ name: names });
    expect(left.map(({ name }) => name).sort()).toEqual([...names].sort());

    const { container, draft } = await render(uniqueName("ecat_cmd"));
    const deployed = await deployDraft(container, draft);
    const [ch] = deployed.config.channels;
    const cmd = await client.channels.retrieve(ch.cmdChannel);
    const state = await client.channels.retrieve(ch.stateChannel);
    const keyOf = (name: string) => left.find((c) => c.name === name)?.key;
    expect(cmd.index).toBe(keyOf(names[0]));
    expect(state.index).toBe(keyOf(names[1]));
  });

  it("should deploy after a lost connection left the new channels with custom names", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const names = [uniqueName("ecat_cmd"), uniqueName("ecat_state")];
    const config = writeConfig([
      {
        ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
        cmdChannelName: names[0],
        stateChannelName: names[1],
      },
    ]);
    const reconnect = failDeletes();
    vi.spyOn(client.ethercat.slaves, "dispatch").mockRejectedValueOnce(
      new Error("the connection is lost"),
    );
    const failed = await renderWrite(config);
    await clickFailedDeploy(failed.container);
    failed.unmount();
    reconnect();
    const left = await client.channels.retrieve({ name: names });
    expect(left).toHaveLength(2);

    const { container, draft } = await renderWrite(config);
    const deployed = await deployDraft(container, draft);
    const [ch] = deployed.config.channels;
    const keyOf = (name: string) => left.find((c) => c.name === name)?.key;
    expect(ch.cmdChannel).toBe(keyOf(names[0]));
    expect(ch.stateChannel).toBe(keyOf(names[1]));
  });

  it("should not take a command index that holds samples", async () => {
    const cmdChannelName = uniqueName("ecat_cmd");
    const live = await client.channels.create({
      name: `${cmdChannelName}_cmd_time`,
      dataType: "timestamp",
      isIndex: true,
    });
    await client.write(TimeStamp.now(), { [live.key]: [TimeStamp.now()] });
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, statuses } = await renderWrite(
      writeConfig([
        {
          ...EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
          cmdChannelName,
        },
      ]),
    );
    await clickDeploy(container);
    await awaitStatus(statuses, /already exists/);
    expect(await client.channels.retrieve({ name: [cmdChannelName] })).toEqual([]);
  });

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
  it("should count the state index and each channel and command index", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    expect(
      await screen.findByText(
        /^Start creates 2 channels and 2 time channels, \d+ channels? in use\.$/,
      ),
    ).toBeTruthy();
  });

  // A renamed command channel holds no name that Start looks for, so only its key shows
  // that Start keeps it.
  it("should count only the state channel and index when the state index is gone", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const config = writeConfig([
      EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY),
    ]);
    const first = await renderWrite(config);
    const firstTask = await deployDraft(first.container, first.draft);
    first.unmount();
    const [bound] = firstTask.config.channels;
    await client.channels.rename(bound.cmdChannel, uniqueName("ecat_renamed_cmd"));
    await deleteStateIndex(slave.key, firstTask.key);

    await renderWrite(config);
    expect(
      await screen.findByText(
        /^Start creates 1 channel and 1 time channel, \d+ channels? in use\.$/,
      ),
    ).toBeTruthy();
  });

  // The footer plans what Start creates apart from Start, so this ties the two.
  it("should create as many channels at Start as it counts", async () => {
    const slave = await createRackSlave(testRack.key, {
      identifier: createIdentifier(),
      pdos: createPDOs(),
    });
    const { container, draft } = await renderWrite(
      writeConfig([EtherCAT.Task.createEntryWriteChannel(slave.key, CONTROL_ENTRY)]),
    );
    const creates = /^Start creates (\d+) channels? and (\d+) time channels?, /;
    const footer = await screen.findByText(creates);
    const [, data, indexes] = creates.exec(footer.textContent ?? "") ?? [];
    const counted = Number(data) + Number(indexes);
    await deployAndAwaitTask(client, container, draft.key, EtherCAT.Task.WRITE_SCHEMAS);
    const created = await client.channels.retrieve({
      where: { name: { startsWith: slave.identifier } },
    });
    expect(created).toHaveLength(counted);
  });
});
