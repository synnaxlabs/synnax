// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  type labjack,
  type project,
  type rack,
  type task,
} from "@synnaxlabs/client";
import { createTestClient, startRackHeartbeat } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Task } from "@/app/task";
import { Task as LabJackTask } from "@/feature/labjack/task";
import { Device } from "@/platform/device";
import { renderMenuItem } from "@/platform/device/testutil";
import { pressSubmit } from "@/platform/modals/testutil";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import {
  answerNextCommand,
  pickChannel,
  reportTaskRunning,
  reportTaskStopped,
} from "@/platform/task/testutil";
import { Session } from "@/session";
import { CaptureStatuses, uniqueToken } from "@/testutil";

const client = createTestClient();

/** Creates a rack whose Driver answers, so a deploy waits for its answer. */
const createRack = async (): Promise<rack.Rack> => {
  const on = await client.racks.create({ name: uniqueName("rack") });
  onTestFinished(await startRackHeartbeat(client, on));
  return on;
};

const createLabJack = async (on: rack.Rack): Promise<labjack.device.Device> =>
  await client.labjack.devices.create({
    rack: on.key,
    name: uniqueName("daq"),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model: "t7",
  });

const createChannel = async (
  params: Partial<channel.New> = {},
): Promise<channel.Channel> =>
  await client.channels.create({
    name: uniqueToken(),
    dataType: DataType.FLOAT32,
    ...params,
  });

const createTask = async (
  on: rack.Rack,
  type: "labjack_read" | "labjack_write",
  device: labjack.device.Device,
  channels: object[],
): Promise<task.Task> =>
  await on.createTask({
    name: uniqueName("task"),
    type,
    config: {
      device: device.key,
      channels: channels.map((entry, i) => ({ key: `${i}`, ...entry })),
    },
  });

interface Entry {
  port: string;
  type: string;
  channel?: channel.Key;
  cmdChannel?: channel.Key;
  stateChannel?: channel.Key;
  range?: number;
}

const entriesOf = async (key: task.Key): Promise<Entry[]> => {
  const { config } = await client.tasks.retrieve({ key });
  return (config as { channels: Entry[] }).channels;
};

/** The only task on the device. */
const taskOn = async ({ key }: labjack.device.Device): Promise<task.Task> => {
  const tasks = await client.tasks.retrieve({
    where: { devices: [{ type: "labjack_device", key }] },
  });
  expect(tasks).toHaveLength(1);
  return tasks[0];
};

type Notices = Parameters<Parameters<typeof CaptureStatuses>[0]["onStatuses"]>[0];

/** The modal with the question, once it shows. */
const findModal = async (question: string | RegExp): Promise<HTMLElement> => {
  const modal = (await screen.findByText(question)).closest("dialog");
  if (modal == null) throw new Error(`${question} is not in a modal`);
  return modal;
};

/** Presses a button of the modal once it takes a press. */
const press = async (modal: HTMLElement, name: RegExp): Promise<void> => {
  const button = await waitFor(() => {
    const found = within(modal).getByRole("button", { name });
    expect(found).not.toHaveAttribute("aria-disabled", "true");
    return found;
  });
  await act(async () => fireEvent.click(button));
};

const openDialog = async (
  device: labjack.device.Device,
  port: string,
  openProject?: project.Key,
) => {
  let notices: Notices = [];
  const { store } = await renderMenuItem(
    <Task.Context>
      <CaptureStatuses
        onStatuses={(next) => {
          notices = next;
        }}
      />
      <Device.FreePorts
        device={{ type: "labjack_device", key: device.key }}
        name={device.name}
        portsOf={(tasks) => LabJackTask.devicePorts(device, tasks)}
        usesOf={(name) => LabJackTask.portUses(device, name)}
      />
    </Task.Context>,
    { client },
  );
  if (openProject != null)
    act(() => void store.dispatch(Session.Project.select(openProject)));
  fireEvent.click(await screen.findByRole("button", { name: /ports used$/ }));
  fireEvent.click(await screen.findByRole("button", { name: `Use ${port}` }));
  const dialog = await findModal(new RegExp(`^Use ${port}\\b.* on ${device.name}$`));
  const nameField = () => within(dialog).getByLabelText("Channel name");
  return {
    dialog,
    notices: () => notices,
    nameField,
    typeName: (name: string) =>
      fireEvent.change(nameField(), { target: { value: name } }),
    pick: async ({ name }: channel.Channel) =>
      await pickChannel(within(dialog).getByLabelText("Channel"), name),
    press: async (name: RegExp) => await press(dialog, name),
  };
};

describe("UsePort", () => {
  it("should offer the channels of the open project and the global ones", async () => {
    const own = await client.projects.create({ name: uniqueName("project") });
    const device = await client.labjack.devices.create({
      rack: (await createRack()).key,
      name: uniqueName("daq"),
      serial: Math.floor(Math.random() * 0xfffffffe) + 1,
      connection: "LJM_ctUSB",
      model: "t7",
      project: own.key,
    });
    const prefix = await createInEachScope(
      client,
      own.key,
      async (name, project) => await createChannel({ name, project }),
    );
    const { dialog } = await openDialog(device, "AIN0", own.key);
    fireEvent.click(within(dialog).getByLabelText("Channel"));
    await expectScopedOptions(prefix, "Search channels...");
  });

  it("should create a channel on the port and deploy a running task by default", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel();
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: ch.key, range: 1 },
    ]);
    await reportTaskRunning(client, read);
    const { dialog, typeName, notices } = await openDialog(device, "AIN6");
    expect(
      await within(dialog).findByText(
        `The channel joins ${read.name}, with the settings of ${ch.name}.`,
      ),
    ).toBeVisible();
    const name = uniqueToken();
    typeName(name);
    const { answered } = await answerNextCommand(client, read, { type: "start" });
    await act(async () => pressSubmit());
    await answered;
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const entries = await entriesOf(read.key);
    expect(entries).toMatchObject([
      { port: "AIN0", channel: ch.key },
      { port: "AIN6", type: "analog", range: 1 },
    ]);
    const created = await client.channels.retrieve(entries[1].channel ?? 0);
    expect(created.name).toBe(name);
    expect(notices()).toMatchObject([
      { variant: "success", name: read.name, message: "Added channel on AIN6" },
    ]);
    expect(notices()[0].description).toBeUndefined();
  });

  it("should leave a stopped task stopped by default", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel();
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: ch.key },
    ]);
    await reportTaskStopped(client, read);
    const redeploy = vi.spyOn(client.tasks, "redeploy");
    onTestFinished(() => redeploy.mockRestore());
    const { dialog, typeName, notices } = await openDialog(device, "AIN6");
    await within(dialog).findByRole("button", { name: /^Create and deploy/ });
    typeName(uniqueToken());
    await act(async () => pressSubmit());
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(await entriesOf(read.key)).toHaveLength(2);
    expect(redeploy).not.toHaveBeenCalled();
    expect(notices()).toMatchObject([
      {
        message: "Added channel on AIN6",
        description: `Deploy ${read.name} for the change to take effect.`,
      },
    ]);
  });

  it("should not start a task that stops during the save", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel();
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: ch.key },
    ]);
    await reportTaskRunning(client, read);
    const redeploy = vi.spyOn(client.tasks, "redeploy");
    const provision = client.tasks.provision.bind(client.tasks);
    const save = vi
      .spyOn(client.tasks, "provision")
      .mockImplementationOnce(async (...args) => {
        const saved = await provision(...args);
        await reportTaskStopped(client, saved);
        await waitFor(async () =>
          expect((await client.tasks.retrieve(read.key)).status?.message).toBe(
            "Task stopped",
          ),
        );
        return saved;
      });
    onTestFinished(() => {
      redeploy.mockRestore();
      save.mockRestore();
    });
    const { dialog, typeName } = await openDialog(device, "AIN6");
    typeName(uniqueToken());
    await within(dialog).findByText(new RegExp(`^The channel joins ${read.name},`));
    await act(async () => pressSubmit());
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(await entriesOf(read.key)).toHaveLength(2);
    expect(redeploy).not.toHaveBeenCalled();
  });

  it("should leave the deploy for later when the user says so", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel();
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: ch.key },
    ]);
    const { dialog, typeName, press, notices } = await openDialog(device, "AIN6");
    typeName(uniqueToken());
    await press(/^Create channel$/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(await entriesOf(read.key)).toHaveLength(2);
    expect(notices()).toMatchObject([
      {
        message: "Added channel on AIN6",
        description: `Deploy ${read.name} for the change to take effect.`,
      },
    ]);
  });

  it("should keep the channel and give the reason when the deploy fails", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel();
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: ch.key },
    ]);
    const { dialog, typeName, press, notices } = await openDialog(device, "AIN6");
    typeName(uniqueToken());
    const { answered } = await answerNextCommand(client, read, {
      type: "start",
      variant: "error",
      message: "The device does not answer",
    });
    await press(/^Create and deploy/);
    await answered;
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(await entriesOf(read.key)).toHaveLength(2);
    await waitFor(() =>
      expect(notices()).toMatchObject([
        {
          variant: "error",
          name: read.name,
          message: "Failed to deploy changes",
          description: expect.stringContaining("The task has the channel on AIN6"),
        },
      ]),
    );
  });

  it("should stay open and give the reason when the Core refuses the task", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const text = await createChannel({ dataType: DataType.STRING, virtual: true });
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: text.key },
    ]);
    const { dialog, typeName, press, notices } = await openDialog(device, "AIN6");
    typeName(uniqueToken());
    await press(/^Create and deploy/);
    await waitFor(() => expect(notices()).toHaveLength(1));
    expect(notices()).toMatchObject([
      {
        variant: "error",
        message: "Failed to create channel",
        description: expect.stringMatching(
          new RegExp(`^channel ${text.name} holds string`, "i"),
        ),
      },
    ]);
    expect(dialog).toBeVisible();
    expect(await entriesOf(read.key)).toHaveLength(1);
  });

  it("should leave no task behind when the Core refuses the channel", async () => {
    const device = await createLabJack(await createRack());
    const { dialog, typeName, press, notices } = await openDialog(device, "AIN2");
    typeName("a..b");
    await press(/^Create channel/);
    await waitFor(() => expect(notices()).toHaveLength(1));
    expect(notices()).toMatchObject([
      { variant: "error", description: "A folder in 'a..' has no name" },
    ]);
    expect(dialog).toBeVisible();
    expect(
      await client.tasks.retrieve({
        where: { devices: [{ type: "labjack_device", key: device.key }] },
      }),
    ).toHaveLength(0);
  });

  it("should give the reason of the Core when the cleanup fails too", async () => {
    const device = await createLabJack(await createRack());
    const { typeName, press, notices } = await openDialog(device, "AIN2");
    const remove = vi
      .spyOn(client.tasks, "delete")
      .mockRejectedValueOnce(new Error("no connection"));
    const log = vi.spyOn(console, "error").mockImplementation(() => {});
    onTestFinished(() => {
      remove.mockRestore();
      log.mockRestore();
    });
    typeName("a..b");
    await press(/^Create channel/);
    await waitFor(() => expect(notices()).toHaveLength(1));
    expect(notices()).toMatchObject([
      { variant: "error", description: "A folder in 'a..' has no name" },
    ]);
    expect(remove).toHaveBeenCalledOnce();
  });

  it("should create a task for a device that has none, without a deploy", async () => {
    const device = await createLabJack(await createRack());
    const { dialog, typeName } = await openDialog(device, "AIN2");
    expect(
      await within(dialog).findByText("Creates a task for the channel."),
    ).toBeVisible();
    const name = uniqueToken();
    typeName(name);
    await act(async () => pressSubmit());
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const created = await taskOn(device);
    const entries = await entriesOf(created.key);
    expect(entries).toMatchObject([{ port: "AIN2", type: "analog" }]);
    const { name: stored } = await client.channels.retrieve(entries[0].channel ?? 0);
    expect(stored).toBe(name);
  });

  it("should create the command and the state of a digital output", async () => {
    const device = await createLabJack(await createRack());
    const { dialog, typeName, press } = await openDialog(device, "EIO0");
    expect(within(dialog).getByText(`Use EIO0 (DIO8) on ${device.name}`)).toBeVisible();
    fireEvent.click(within(dialog).getByText("Digital output"));
    const name = uniqueToken();
    typeName(name);
    await press(/^Create channels/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const [entry] = await entriesOf((await taskOn(device)).key);
    expect(entry).toMatchObject({ port: "DIO8", type: "digital" });
    const names = await Promise.all(
      [entry.cmdChannel, entry.stateChannel].map(
        async (key) => (await client.channels.retrieve(key ?? 0)).name,
      ),
    );
    expect(names).toEqual([`${name}_cmd`, `${name}_state`]);
  });

  it("should start in the folder of the last channel of its kind", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const folder = await client.groups.create({
      name: uniqueToken(),
      scope: "channel",
    });
    const ch = await createChannel({ group: folder.key });
    const read = await createTask(on, "labjack_read", device, [
      { type: "digital", port: "DIO4", channel: ch.key },
      { type: "analog", port: "AIN0", channel: (await createChannel()).key },
    ]);
    const { dialog, nameField, typeName, press } = await openDialog(device, "FIO5");
    await waitFor(() => expect(nameField()).toHaveValue(`${folder.name}.`));
    // A digital line has no settings to copy.
    expect(within(dialog).getByText(`The channel joins ${read.name}.`)).toBeVisible();
    typeName(`${folder.name}.${uniqueToken()}`);
    await press(/^Create channel$/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const { channel: key = 0 } = (await entriesOf(read.key))[2];
    expect((await client.channels.retrieve(key)).group).toBe(folder.key);
  });

  it("should join the task with the most channels", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [a, b, c] = [
      await createChannel(),
      await createChannel(),
      await createChannel(),
    ];
    await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: a.key },
    ]);
    const most = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN1", channel: b.key },
      { type: "analog", port: "AIN2", channel: c.key },
    ]);
    const { dialog } = await openDialog(device, "AIN6");
    expect(
      await within(dialog).findByText(new RegExp(`^The channel joins ${most.name},`)),
    ).toBeVisible();
  });

  it("should count only the channels of its kind", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const channels = [];
    for (let i = 0; i < 3; i++) channels.push(await createChannel());
    const [a, b, c] = channels;
    await createTask(on, "labjack_read", device, [
      { type: "digital", port: "DIO4", channel: a.key },
      { type: "digital", port: "DIO5", channel: b.key },
    ]);
    const analog = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: c.key },
    ]);
    const { dialog } = await openDialog(device, "AIN6");
    expect(
      await within(dialog).findByText(new RegExp(`^The channel joins ${analog.name},`)),
    ).toBeVisible();
  });

  it("should join the task that the user picks", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [a, b, c] = [
      await createChannel(),
      await createChannel(),
      await createChannel(),
    ];
    const fewer = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: a.key },
    ]);
    const most = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN1", channel: b.key },
      { type: "analog", port: "AIN2", channel: c.key },
    ]);
    const { dialog, typeName, press } = await openDialog(device, "AIN6");
    fireEvent.click(await within(dialog).findByLabelText("Task"));
    fireEvent.click(await screen.findByRole("option", { name: fewer.name }));
    typeName(uniqueToken());
    await press(/^Create channel$/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(await entriesOf(fewer.key)).toHaveLength(2);
    expect(await entriesOf(most.key)).toHaveLength(2);
  });

  it("should drop a picked channel that the other type does not take", async () => {
    const device = await createLabJack(await createRack());
    const loose = await createChannel();
    const { dialog, pick, nameField } = await openDialog(device, "EIO0");
    await pick(loose);
    await waitFor(() =>
      expect(within(dialog).queryByLabelText("Channel name")).toBeNull(),
    );
    fireEvent.click(within(dialog).getByText("Digital output"));
    await waitFor(() => expect(nameField()).toBeVisible());
  });

  it("should put a channel with no source on the port", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [ch, loose] = [await createChannel(), await createChannel()];
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: ch.key },
    ]);
    const { dialog, pick, press } = await openDialog(device, "AIN6");
    await pick(loose);
    await press(/^Use channel$/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(await entriesOf(read.key)).toMatchObject([
      { port: "AIN0", channel: ch.key },
      { port: "AIN6", channel: loose.key },
    ]);
  });

  it("should move a channel that another port has", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel();
    const read = await createTask(on, "labjack_read", device, [
      { type: "analog", port: "AIN0", channel: ch.key },
    ]);
    const { dialog, pick } = await openDialog(device, "AIN6");
    await pick(ch);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const move = await findModal(`Change source of ${ch.name}`);
    await waitFor(() =>
      expect(within(move).getByLabelText(`Port of ${ch.name}`)).toHaveTextContent(
        "AIN6",
      ),
    );
    await press(move, /^Change source/);
    await waitFor(() => expect(move).not.toBeInTheDocument());
    expect(await entriesOf(read.key)).toMatchObject([
      { port: "AIN6", channel: ch.key },
    ]);
  });
});
