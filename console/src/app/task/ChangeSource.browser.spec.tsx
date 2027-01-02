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
  type Synnax,
  task,
  TimeStamp,
} from "@synnaxlabs/client";
import {
  createTestClient,
  RoleClients,
  startRackHeartbeat,
} from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  cleanup,
  fireEvent,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Task } from "@/app/task";
import { createModbusServer } from "@/feature/modbus/testutil";
import { createNIDevice } from "@/feature/ni/task/testutil";
import { createIntegerCopier } from "@/platform/arc/testutil";
import { Device } from "@/platform/device";
import { renderMenuItem } from "@/platform/device/testutil";
import { createInEachScope, expectScopedOptions } from "@/platform/project/testutil";
import { answerNextCommand } from "@/platform/task/testutil";
import { CaptureStatuses, pickOption } from "@/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const createRack = async (): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rack") });

const createLabJack = async (
  on: rack.Rack,
  model: labjack.device.Model = "t7",
): Promise<labjack.device.Device> =>
  await client.labjack.devices.create({
    rack: on.key,
    name: uniqueName("daq"),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model,
  });

const createChannels = async (count: number): Promise<channel.Channel[]> =>
  await client.channels.create(
    Array.from({ length: count }, () => ({
      name: uniqueName("ch").replaceAll("-", "_"),
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );

type Ports = Record<string, channel.Channel>;

const createRead = async (
  on: rack.Rack,
  device: labjack.device.Device,
  ports: Ports,
  project?: project.Key,
): Promise<task.Task> =>
  await on.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    project,
    config: {
      device: device.key,
      channels: Object.entries(ports).map(([port, ch]) => ({
        key: port,
        type: "analog",
        port,
        channel: ch.key,
      })),
    },
  });

/** Creates a task that writes outputs, each with a command and a state channel. */
const createWrite = async (
  on: rack.Rack,
  device: labjack.device.Device,
  ports: Record<string, [channel.Channel, channel.Channel]>,
): Promise<task.Task> =>
  await on.createTask({
    name: uniqueName("write"),
    type: "labjack_write",
    config: {
      device: device.key,
      channels: Object.entries(ports).map(([port, [cmd, state]]) => ({
        key: port,
        type: "analog",
        port,
        cmdChannel: cmd.key,
        stateChannel: state.key,
      })),
    },
  });

/** Creates a task that reads holding registers, each by its address. */
const createModbusRead = async (
  on: rack.Rack,
  device: string,
  registers: Record<number, channel.Channel>,
): Promise<task.Task> =>
  await on.createTask({
    name: uniqueName("modbus"),
    type: "modbus_read",
    config: {
      device,
      channels: Object.entries(registers).map(([address, ch]) => ({
        key: address,
        type: "holding_register",
        address: Number(address),
        dataType: "float32",
        channel: ch.key,
      })),
    },
  });

/** The device and the ports that a stored task reads, by the key of the channel. */
const stored = async (key: task.Key) => {
  const { config } = await client.tasks.retrieve({ key });
  const { device, channels } = config as {
    device: string;
    channels: { port: string; channel: channel.Key }[];
  };
  return {
    device,
    ports: Object.fromEntries(channels.map(({ port, channel }) => [channel, port])),
  };
};

const setRunning = async (
  { key, name }: task.Task,
  running: boolean = true,
): Promise<void> => {
  await client.statuses.set({
    owner: task.resourceID(key),
    name,
    variant: "success",
    message: running ? "Running" : "Stopped",
    time: TimeStamp.now(),
    details: { running, data: {} },
  });
};

type Notices = Parameters<Parameters<typeof CaptureStatuses>[0]["onStatuses"]>[0];

const renderItem = async (channels: channel.Channel[], as: Synnax = client) => {
  let notices: Notices = [];
  await renderMenuItem(
    <Task.Context>
      <CaptureStatuses
        onStatuses={(next) => {
          notices = next;
        }}
      />
      <Device.ChangeSourceMenuItem keys={channels.map(({ key }) => key)} />
      <span>rendered</span>
    </Task.Context>,
    { client: as },
  );
  await screen.findByText("rendered");
  return { notices: () => notices };
};

/** The menu item, for an input and for an output. */
const ITEM = /^Change (source|output)$/;

const openDialog = async (...channels: channel.Channel[]) => {
  const { notices } = await renderItem(channels);
  fireEvent.click(await screen.findByText(ITEM));
  const dialog = await screen.findByRole("dialog");
  const select = async (label: string | RegExp, option: RegExp): Promise<void> => {
    fireEvent.click(await within(dialog).findByLabelText(label));
    fireEvent.click(await screen.findByRole("option", { name: option }));
  };
  return {
    dialog,
    notices,
    pickPort: async (name: string, option: RegExp) =>
      await select(`Port of ${name}`, option),
    pickDevice: async (from: string, to: string) => {
      fireEvent.click(await within(dialog).findByText(from));
      await pickOption(to, "Search LabJack devices...");
    },
    portOf: (name: string) => within(dialog).getByLabelText(`Port of ${name}`),
    button: (name: RegExp) => within(dialog).getByRole("button", { name }),
    /** Presses a button of the dialog once it takes a press. */
    press: async (name: RegExp): Promise<void> => {
      const button = await waitFor(() => {
        const found = within(dialog).getByRole("button", { name });
        expect(found).not.toHaveAttribute("aria-disabled", "true");
        return found;
      });
      await act(async () => fireEvent.click(button));
    },
  };
};

const typeAddress = (input: HTMLElement, text: string): void => {
  fireEvent.focus(input);
  fireEvent.change(input, { target: { value: text } });
  fireEvent.blur(input);
};

const SAVE = /^Change (source|output)/;

describe("ChangeSource", () => {
  describe("menu item", () => {
    it("should show nothing for a channel that no device uses", async () => {
      await renderItem(await createChannels(1));
      expect(screen.queryByText(ITEM)).toBeNull();
    });

    it("should show nothing without permission to update the task", async () => {
      const on = await createRack();
      const [ch] = await createChannels(1);
      await createRead(on, await createLabJack(on), { AIN0: ch });
      await renderItem([ch], await roles.get("Viewer"));
      expect(screen.queryByText(ITEM)).toBeNull();
    });

    it("should show nothing for channels on two kinds of device", async () => {
      const on = await createRack();
      const [a, b] = await createChannels(2);
      await createRead(on, await createLabJack(on), { AIN0: a });
      const { key } = await createModbusServer(client, { rack: on.key });
      await createModbusRead(on, key, { 4: b });
      await renderItem([a, b]);
      expect(screen.queryByText(ITEM)).toBeNull();
    });
  });

  describe("button", () => {
    const renderButton = async (ch: channel.Channel, as: Synnax = client) => {
      await renderMenuItem(
        <Task.Context>
          <Device.ChangeSourceButton keys={[ch.key]} />
          <span>rendered</span>
        </Task.Context>,
        { client: as },
      );
      await screen.findByText("rendered");
    };

    it("should open the dialog of the channel", async () => {
      const on = await createRack();
      const [ch] = await createChannels(1);
      await createRead(on, await createLabJack(on), { AIN0: ch });
      await renderButton(ch);
      fireEvent.click(await screen.findByRole("button", { name: "Change source" }));
      expect(await screen.findByText(`Change source of ${ch.name}`)).toBeVisible();
    });

    it("should name the output of a command", async () => {
      const on = await createRack();
      const [cmd, state] = await createChannels(2);
      await createWrite(on, await createLabJack(on), { DAC0: [cmd, state] });
      await renderButton(cmd);
      expect(
        await screen.findByRole("button", { name: "Change output" }),
      ).toBeVisible();
    });

    it("should show nothing for a channel that no device uses", async () => {
      const [ch] = await createChannels(1);
      await renderButton(ch);
      expect(screen.queryByRole("button", { name: ITEM })).toBeNull();
    });

    it("should show nothing without permission to update the task", async () => {
      const on = await createRack();
      const [ch] = await createChannels(1);
      await createRead(on, await createLabJack(on), { AIN0: ch });
      await renderButton(ch, await roles.get("Viewer"));
      expect(screen.queryByRole("button", { name: ITEM })).toBeNull();
    });
  });

  describe("devices", () => {
    const createDevices = async (on: rack.Rack, own: project.Key): Promise<string> =>
      await createInEachScope(
        client,
        own,
        async (name, project) =>
          await client.labjack.devices.create({
            rack: on.key,
            name,
            serial: Math.floor(Math.random() * 0xfffffffe) + 1,
            connection: "LJM_ctUSB",
            model: "t7",
            project,
          }),
      );

    it("should offer those that the task of the channel can use", async () => {
      const own = await client.projects.create({ name: uniqueName("project") });
      const on = await createRack();
      const device = await createLabJack(on);
      const [ch] = await createChannels(1);
      await createRead(on, device, { AIN0: ch }, own.key);
      const prefix = await createDevices(on, own.key);
      const { dialog } = await openDialog(ch);
      fireEvent.click(await within(dialog).findByText(device.name));
      await expectScopedOptions(prefix, "Search LabJack devices...");
    });

    it("should offer only the global ones to tasks in two projects", async () => {
      const own = await client.projects.create({ name: uniqueName("project") });
      const second = await client.projects.create({ name: uniqueName("project") });
      const on = await createRack();
      const device = await createLabJack(on);
      const [a, b] = await createChannels(2);
      await createRead(on, device, { AIN0: a }, own.key);
      await createRead(on, device, { AIN1: b }, second.key);
      const prefix = await createDevices(on, own.key);
      const { dialog } = await openDialog(a, b);
      fireEvent.click(await within(dialog).findByText(device.name));
      await expectScopedOptions(prefix, "Search LabJack devices...", "global");
    });
  });

  it("should change the source of a channel to another port of its device", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [a, b] = await createChannels(2);
    const { key } = await createRead(on, device, { AIN0: a, AIN1: b });
    const { dialog, pickPort, press, notices } = await openDialog(a);
    await pickPort(a.name, /^AIN5$/);
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect((await stored(key)).ports).toEqual({ [a.key]: "AIN5", [b.key]: "AIN1" });
    expect(notices()).toMatchObject([
      { variant: "success", name: a.name, message: "Changed source" },
    ]);
    expect(notices()[0].description).toBeUndefined();
  });

  it("should not save before the source changes", async () => {
    const on = await createRack();
    const [ch] = await createChannels(1);
    await createRead(on, await createLabJack(on), { AIN0: ch });
    const { dialog, portOf } = await openDialog(ch);
    await waitFor(() => expect(portOf(ch.name)).toHaveTextContent("AIN0"));
    expect(within(dialog).getByRole("button", { name: SAVE })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("should name the channel on a taken port, and swap the two", async () => {
    const on = await createRack();
    const [a, b] = await createChannels(2);
    const { key } = await createRead(on, await createLabJack(on), { AIN0: a, AIN1: b });
    const { dialog, pickPort, press } = await openDialog(a);
    await pickPort(a.name, new RegExp(`^AIN1 ?${b.name}$`));
    expect(await within(dialog).findByText(`${b.name} goes to AIN0.`)).toBeVisible();
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect((await stored(key)).ports).toEqual({ [a.key]: "AIN1", [b.key]: "AIN0" });
  });

  it("should say when a channel in the dialog moves for another one", async () => {
    const on = await createRack();
    const [a, b] = await createChannels(2);
    const { key } = await createRead(on, await createLabJack(on), { AIN0: a, AIN1: b });
    const { dialog, pickPort, press } = await openDialog(a, b);
    await pickPort(a.name, new RegExp(`^AIN1 ?${b.name}$`));
    expect(await within(dialog).findByText(`${b.name} goes to AIN0.`)).toBeVisible();
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect((await stored(key)).ports).toEqual({ [a.key]: "AIN1", [b.key]: "AIN0" });
  });

  it("should not swap with a channel that took the port after the plan", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [cmdA, stateA, cmdB, stateB] = await createChannels(4);
    const { key } = await createWrite(on, device, { DAC0: [cmdA, stateA] });
    const { dialog, pickPort, press, button, notices } = await openDialog(cmdA, stateA);
    await pickPort(`${cmdA.name}, ${stateA.name}`, /^DAC1$/);
    await waitFor(() =>
      expect(button(SAVE)).not.toHaveAttribute("aria-disabled", "true"),
    );
    await createWrite(on, device, { DAC1: [cmdB, stateB] });
    await press(SAVE);
    await waitFor(() =>
      expect(notices()).toMatchObject([
        { variant: "error", description: expect.stringContaining("DAC1 is taken by") },
      ]),
    );
    expect(dialog).toBeInTheDocument();
    const { config } = await client.tasks.retrieve({ key });
    expect(config).toMatchObject({ channels: [{ port: "DAC0" }] });
  });

  it("should name the channel that uses the terminal of a port by another name", async () => {
    const on = await createRack();
    const device = await createLabJack(on, "t4");
    const [a, cmd, state] = await createChannels(3);
    await createRead(on, device, { AIN0: a });
    await on.createTask({
      name: uniqueName("write"),
      type: "labjack_write",
      config: {
        device: device.key,
        channels: [
          {
            key: "DIO4",
            type: "digital",
            port: "DIO4",
            cmdChannel: cmd.key,
            stateChannel: state.key,
          },
        ],
      },
    });
    const { dialog, pickPort, button } = await openDialog(a);
    await pickPort(a.name, new RegExp(`^AIN4 ?FIO4 ?${cmd.name}, ${state.name}$`));
    expect(
      await within(dialog).findByText(
        /AIN4 is on the terminal of DIO4, which is taken/,
      ),
    ).toBeVisible();
    expect(button(SAVE)).toHaveAttribute("aria-disabled", "true");
  });

  it("should put channels on the free ports of another device", async () => {
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const [a, b, c] = await createChannels(3);
    const from = await createRead(on, left, { AIN0: a, AIN1: b });
    const to = await createRead(on, right, { AIN0: c });
    const { dialog, pickDevice, portOf, press } = await openDialog(a, b);
    await pickDevice(left.name, right.name);
    await waitFor(() => expect(portOf(b.name)).toHaveTextContent("AIN1"));
    expect(portOf(a.name)).toHaveTextContent("AIN2");
    expect(
      await within(dialog).findByText(`Adds to the task ${to.name}.`),
    ).toBeVisible();
    expect(
      within(dialog).getByText(`${from.name} has no channels left.`),
    ).toBeVisible();
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(await stored(to.key)).toEqual({
      device: right.key,
      ports: { [c.key]: "AIN0", [a.key]: "AIN2", [b.key]: "AIN1" },
    });
    expect((await stored(from.key)).ports).toEqual({});
  });

  it("should ask for the task when several use the new device", async () => {
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const [a, b, c] = await createChannels(3);
    await createRead(on, left, { AIN0: a });
    await createRead(on, right, { AIN1: b });
    const second = await createRead(on, right, { AIN2: c });
    const { dialog, pickDevice, press } = await openDialog(a);
    await pickDevice(left.name, right.name);
    await within(dialog).findByText("Several tasks use this device");
    fireEvent.click(within(dialog).getByText("Select task"));
    fireEvent.click(await screen.findByRole("option", { name: second.name }));
    await within(dialog).findByText(`Adds to the task ${second.name}.`);
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect((await stored(second.key)).ports).toEqual({
      [c.key]: "AIN2",
      [a.key]: "AIN0",
    });
  });

  it("should change an output with its state, and ask when no port is free", async () => {
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const [cmd, state, cmdA, stateA, cmdB, stateB] = await createChannels(6);
    await createWrite(on, left, { DAC0: [cmd, state] });
    await createWrite(on, right, { DAC0: [cmdA, stateA], DAC1: [cmdB, stateB] });
    const { dialog, pickDevice, pickPort } = await openDialog(cmd, state);
    const name = `${cmd.name}, ${state.name}`;
    await pickDevice(left.name, right.name);
    await within(dialog).findByText("No free port. Pick one to swap.");
    await pickPort(name, /^DAC1/);
    expect(
      await within(dialog).findByText(
        `${cmdB.name}, ${stateB.name} go to DAC0 on ${left.name}.`,
      ),
    ).toBeVisible();
  });

  it("should say output for a command, and source for its state", async () => {
    const on = await createRack();
    const [cmd, state] = await createChannels(2);
    await createWrite(on, await createLabJack(on), { DAC0: [cmd, state] });
    const { dialog, pickPort, press, notices } = await openDialog(cmd);
    expect(within(dialog).getByText(`Change output of ${cmd.name}`)).toBeVisible();
    await pickPort(cmd.name, /^DAC1$/);
    await press(/^Change output$/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(notices()).toMatchObject([{ name: cmd.name, message: "Changed output" }]);
    cleanup();
    const second = await openDialog(state);
    expect(
      within(second.dialog).getByText(`Change source of ${state.name}`),
    ).toBeVisible();
  });

  it("should offer to deploy a running task, and say what waits without it", async () => {
    const on = await createRack();
    const [ch] = await createChannels(1);
    const read = await createRead(on, await createLabJack(on), { AIN0: ch });
    await setRunning(read);
    const { dialog, pickPort, press, notices } = await openDialog(ch);
    await pickPort(ch.name, /^AIN3$/);
    await within(dialog).findByRole("button", { name: "Change and deploy" });
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(notices()).toMatchObject([
      {
        message: "Changed source",
        description: `Deploy ${read.name} for the change to take effect.`,
      },
    ]);
  });

  it("should say why the Core refuses to deploy the task", async () => {
    const on = await createRack();
    const [ch] = await createChannels(1);
    const text = await client.channels.create({
      name: uniqueName("text").replaceAll("-", "_"),
      dataType: DataType.STRING,
      virtual: true,
    });
    const ports = { AIN0: ch, AIN1: text };
    const read = await createRead(on, await createLabJack(on), ports);
    await setRunning(read);
    const { dialog, pickPort, press, notices } = await openDialog(ch);
    await pickPort(ch.name, /^AIN3$/);
    await press(/^Change and deploy$/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const reason = `again. Channel ${text.name} holds string`;
    expect(notices()).toMatchObject([
      {
        variant: "error",
        message: "Failed to deploy the new source",
        description: expect.stringContaining(reason),
      },
    ]);
  });

  // The deploy turns the int16 channel into decimals, so the automation does not
  // compile.
  const openStopping = async () => {
    const on = await createRack();
    // The Core ends the wait for an answer when a rack has no heartbeat.
    onTestFinished(await startRackHeartbeat(client, on));
    const { arc, input } = await createIntegerCopier();
    const read = await createRead(on, await createLabJack(on), { AIN0: input });
    await setRunning(read);
    const source = await openDialog(input);
    await source.pickPort(input.name, /^AIN3$/);
    await source.press(/^Change and deploy$/);
    const question = await screen.findByRole("dialog", { name: /data types/ });
    return { ...source, question, arc, input, read };
  };

  it("should save, then name the automations that a deploy stops", async () => {
    const { dialog, notices, question, arc, input, read } = await openStopping();
    expect(within(question).getByText(arc.name)).toBeVisible();
    expect((await stored(read.key)).ports).toEqual({ [input.key]: "AIN3" });
    fireEvent.click(within(question).getByRole("button", { name: /^Cancel/ }));
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(notices()).toMatchObject([
      {
        message: "Changed source",
        description: `Deploy ${read.name} for the change to take effect.`,
      },
    ]);
    const { dataType } = await client.channels.retrieve(input.key);
    expect(dataType.toString()).toBe("int16");
  });

  it("should deploy and restart the task after the answer", async () => {
    const { dialog, notices, question, input, read } = await openStopping();
    const { answered } = await answerNextCommand(client, read, { type: "start" });
    fireEvent.click(within(question).getByRole("button", { name: /^Deploy/ }));
    await answered;
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(notices()).toMatchObject([{ message: "Changed source" }]);
    expect(notices()[0].description).toBeUndefined();
    const { dataType } = await client.channels.retrieve(input.key);
    expect(dataType.isFloat).toBe(true);
  });

  it("should correct the unit of the channel when the answer says so", async () => {
    const on = await createRack();
    onTestFinished(await startRackHeartbeat(client, on));
    const ch = await client.channels.create({
      name: uniqueName("inlet").replaceAll("-", "_"),
      dataType: DataType.FLOAT64,
      virtual: true,
      unit: "psi",
    });
    const read = await createRead(on, await createLabJack(on), { AIN0: ch });
    await setRunning(read);
    const { dialog, pickPort, press } = await openDialog(ch);
    await pickPort(ch.name, /^AIN3$/);
    await press(/^Change and deploy$/);
    const question = within(await screen.findByRole("dialog", { name: /unit/ }));
    fireEvent.click(question.getByText("It was always V"));
    const { answered } = await answerNextCommand(client, read, { type: "start" });
    fireEvent.click(question.getByRole("button", { name: /^Deploy/ }));
    await answered;
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const { units } = await createTestClient().channels.retrieve(ch.key);
    expect(Object.values(units ?? {})).toEqual(["V"]);
  });

  it("should start the task that takes the channel of a running one", async () => {
    const on = await createRack();
    onTestFinished(await startRackHeartbeat(client, on));
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const [a, b] = await createChannels(2);
    const from = await createRead(on, left, { AIN0: a });
    const to = await createRead(on, right, { AIN1: b });
    await setRunning(from);
    const { dialog, pickDevice, press } = await openDialog(a);
    await pickDevice(left.name, right.name);
    const { answered: stopped } = await answerNextCommand(client, from, {
      type: "stop",
    });
    const { answered: started } = await answerNextCommand(client, to, {
      type: "start",
    });
    await press(/^Change and deploy$/);
    await stopped;
    await started;
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect((await stored(to.key)).ports).toMatchObject({ [b.key]: "AIN1" });
  });

  it("should leave a task alone that stops while the question is open", async () => {
    const { dialog, notices, question, input, read } = await openStopping();
    await setRunning(read, false);
    fireEvent.click(within(question).getByRole("button", { name: /^Deploy/ }));
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(notices()).toMatchObject([{ message: "Changed source" }]);
    const { dataType } = await client.channels.retrieve(input.key);
    expect(dataType.toString()).toBe("int16");
  });

  it("should not ask when the task stopped after the plan", async () => {
    const on = await createRack();
    const [ch] = await createChannels(1);
    const read = await createRead(on, await createLabJack(on), { AIN0: ch });
    await setRunning(read);
    const { dialog, pickPort, press, button, notices } = await openDialog(ch);
    await pickPort(ch.name, /^AIN3$/);
    await waitFor(() => expect(button(/^Change and deploy$/)).toBeVisible());
    await setRunning(read, false);
    await press(/^Change and deploy$/);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(notices()).toMatchObject([{ message: "Changed source" }]);
    expect(notices()[0].description).toBeUndefined();
  });

  it("should take a typed address, and show why the Core refuses one", async () => {
    const on = await createRack();
    const [ch] = await createChannels(1);
    const { key: server } = await createModbusServer(client, { rack: on.key });
    const { key } = await createModbusRead(on, server, { 4: ch });
    const { dialog, press } = await openDialog(ch);
    const address = await within(dialog).findByLabelText(`Address of ${ch.name}`);
    await waitFor(() => expect(address).toHaveValue("Holding register 4"));
    typeAddress(address, "nothing");
    await within(dialog).findByText(/nothing/);
    typeAddress(address, "Holding register 9");
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const { config } = await client.tasks.retrieve({ key });
    expect(config).toMatchObject({ channels: [{ address: 9, channel: ch.key }] });
  });

  it("should take a typed address for a device whose ports no scan has found", async () => {
    const device = await createNIDevice(client);
    const [ch] = await createChannels(1);
    const { key } = await client.tasks.create({
      name: uniqueName("read"),
      type: "ni_analog_read",
      rack: device.rack,
      config: {
        channels: [
          {
            key: "a",
            type: "ai_voltage",
            device: device.key,
            port: 0,
            terminalConfig: "RSE",
            channel: ch.key,
          },
        ],
      },
    });
    const { dialog, portOf, press } = await openDialog(ch);
    await waitFor(() => expect(portOf(ch.name)).toHaveValue("ai0"));
    typeAddress(portOf(ch.name), "ai3");
    await press(SAVE);
    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    const { config } = await client.tasks.retrieve({ key });
    expect(config).toMatchObject({ channels: [{ port: 3, channel: ch.key }] });
  });

  // Regression: Flux keeps an answer that no cache serves, so the dialog showed the
  // ports and the plan of its first opening until the Console closed.
  it("should read the ports and the plan again each time it opens", async () => {
    const on = await createRack();
    const device = await createLabJack(on);
    const [cmdA, stateA, cmdB, stateB] = await createChannels(4);
    const name = `${cmdA.name}, ${stateA.name}`;
    await createWrite(on, device, { DAC0: [cmdA, stateA] });
    const first = await openDialog(cmdA, stateA);
    await first.pickPort(name, /^DAC1$/);
    await waitFor(() =>
      expect(first.button(SAVE)).not.toHaveAttribute("aria-disabled", "true"),
    );
    cleanup();
    await createWrite(on, device, { DAC1: [cmdB, stateB] });
    const { dialog, pickPort } = await openDialog(cmdA, stateA);
    const other = `${cmdB.name}, ${stateB.name}`;
    await pickPort(name, new RegExp(`^DAC1 ?${other}$`));
    expect(await within(dialog).findByText(`${other} go to DAC0.`)).toBeVisible();
  });
});
