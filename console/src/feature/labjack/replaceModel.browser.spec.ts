// Copyright 2026 Synnax Labs, Inc.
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
  labjack,
  type rack,
  status,
  type task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { LabJack } from "@/feature/labjack";
import { Device } from "@/platform/device";
import { createResource, renderTreeContextMenu } from "@/platform/tree/testutil";

const client = createTestClient();

const createRack = async (): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rack") });

const createDevice = async (
  on: rack.Rack,
  model: labjack.device.Model,
  identifier: string = "",
): Promise<labjack.device.Device> =>
  await client.labjack.devices.create({
    rack: on.key,
    name: uniqueName(model),
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model,
    identifier,
  });

/** Creates a device that nobody configured, which the scan found. */
const createFree = async (
  on: rack.Rack,
  model: labjack.device.Model,
): Promise<labjack.device.Device> => {
  const device = await createDevice(on, model);
  await client.statuses.set(
    status.create<typeof labjack.device.statusDetailsZ>({
      owner: labjack.device.resourceID(device.key),
      name: device.name,
      variant: "success",
      message: "Device present",
      details: { rack: on.key, device: device.key, connected: true },
    }),
  );
  return device;
};

const createChannels = async (...names: string[]): Promise<channel.Channel[]> =>
  await client.channels.create(
    names.map((name) => ({
      name: uniqueName(name).replaceAll("-", "_"),
      dataType: DataType.FLOAT32,
      virtual: true,
    })),
  );

type Entry = { port: string; channel: channel.Channel; type?: string; range?: number };

const createRead = async (
  on: rack.Rack,
  device: labjack.device.Device,
  entries: Entry[],
): Promise<task.Task> =>
  await on.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    config: {
      device: device.key,
      channels: entries.map(({ port, channel, type = "analog", range = 10 }) => ({
        key: port,
        type,
        port,
        channel: channel.key,
        ...(type === "analog" && { range }),
      })),
    },
  });

const openReplace = async ({
  key,
  name,
  rack,
}: labjack.device.Device): Promise<HTMLElement> => {
  const { ContextMenu } = LabJack.TREE_ITEMS.labjack_device;
  if (ContextMenu == null) throw new Error("no device menu");
  await renderTreeContextMenu(ContextMenu, {
    client,
    resources: [createResource(labjack.device.resourceID(key), name)],
    rootID: Device.SCOPE_RESOURCE_ID,
    parentID: { type: "rack", key: String(rack) },
  });
  fireEvent.click(await screen.findByText("Replace device"));
  await screen.findByText(`Replace ${name}`);
  return screen.getByRole("dialog");
};

const openPorts = async (dialog: HTMLElement, ch: channel.Channel): Promise<void> => {
  const name = `Port of ${ch.name}`;
  fireEvent.click(await within(dialog).findByRole("button", { name }));
  await screen.findByRole("listbox");
};

const findPort = async (port: string): Promise<HTMLElement> =>
  await screen.findByRole("option", { name: new RegExp(`^${port}(?!\\d)`) });

const save = async (dialog: HTMLElement): Promise<void> => {
  const button = within(dialog).getByRole("button", { name: /^Replace/ });
  await waitFor(() => expect(button.getAttribute("aria-disabled")).toBeNull());
  fireEvent.click(button);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
};

/** The port of each entry of a stored task, and "off" for one that is off. */
const stored = async ({ key }: task.Task): Promise<string[]> => {
  const { config } = await client.tasks.retrieve({ key });
  const { channels } = config as { channels: { port: string; disabled: boolean }[] };
  return channels.map(({ port, disabled }) => (disabled ? "off" : port));
};

describe("Replace a LabJack with another model", () => {
  it("should list the same model first, each with its model", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    const others = [await createFree(on, "t4"), await createFree(on, "t7")];
    const dialog = await openReplace(old);
    // The one free T7 is picked already.
    fireEvent.click(await within(dialog).findByText(others[1].name));
    const options = await screen.findAllByRole("option");
    expect(options.map((o) => o.textContent)).toEqual([
      `${others[1].name}T7LJM_ctUSB`,
      `${others[0].name}T4LJM_ctUSB`,
    ]);
  });

  it("should list only the channels that do not fit, and switch them off", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    const next = await createFree(on, "t4");
    const [fits, low, high] = await createChannels("fits", "low", "high");
    const read = await createRead(on, old, [
      { port: "AIN0", channel: fits },
      { port: "AIN4", channel: low },
      { port: "AIN12", channel: high },
    ]);
    const dialog = await openReplace(old);
    await within(dialog).findByText("2 channels do not fit the T4");
    within(dialog).getByText("AIN4 of a T4 reads 0 to 2.5 V");
    within(dialog).getByText("A T4 has no port AIN12");
    within(dialog).getByText(`${fits.name}: coarser readings (12-bit).`);
    within(dialog).getByText("2 channels stay in their tasks, switched off.");
    expect(within(dialog).queryByText(fits.name)).toBeNull();
    await save(dialog);
    expect(await stored(read)).toEqual(["AIN0", "off", "off"]);
    const { model, serial, name } = await client.labjack.devices.retrieve(old.key);
    expect({ model, serial, name }).toEqual({
      model: "t4",
      serial: next.serial,
      name: old.name,
    });
  });

  it("should move a channel to the port that the person picks", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    await createFree(on, "t4");
    const [a, b] = await createChannels("a", "b");
    const read = await createRead(on, old, [
      { port: "AIN12", channel: a },
      { port: "AIN13", channel: b },
    ]);
    const dialog = await openReplace(old);
    await within(dialog).findByText("2 channels do not fit the T4");
    await openPorts(dialog, a);
    fireEvent.click(await findPort("AIN1"));
    await within(dialog).findByText(`${b.name} stays in its task, switched off.`);
    await openPorts(dialog, b);
    const next = await findPort("AIN2");
    // The port of the other line is no longer free.
    expect(screen.queryByRole("option", { name: /^AIN1(?!\d)/ })).toBeNull();
    fireEvent.click(next);
    await waitFor(() => expect(within(dialog).queryByText(/switched off/)).toBeNull());
    await save(dialog);
    expect(await stored(read)).toEqual(["AIN1", "AIN2"]);
  });

  it("should offer no port on the terminal of a channel that stays", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    await createFree(on, "t4");
    const [digital, high] = await createChannels("digital", "high");
    await createRead(on, old, [
      { port: "DIO5", channel: digital, type: "digital" },
      { port: "AIN12", channel: high },
    ]);
    const dialog = await openReplace(old);
    await openPorts(dialog, high);
    expect((await findPort("AIN4")).textContent).toContain("0 to 2.5 V");
    expect((await findPort("AIN3")).textContent).not.toContain("V");
    expect(screen.queryByRole("option", { name: /^AIN5/ })).toBeNull();
  });

  it("should say why the Core refuses a port", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    await createFree(on, "t4");
    const [high, late] = await createChannels("high", "late");
    await createRead(on, old, [{ port: "AIN12", channel: high }]);
    const dialog = await openReplace(old);
    await openPorts(dialog, high);
    const port = await findPort("AIN4");
    // The terminal was free when the dialog opened.
    const { name } = await createRead(on, old, [
      { port: "DIO4", channel: late, type: "digital" },
    ]);
    fireEvent.click(port);
    await within(dialog).findByText(
      `AIN4 is on the terminal of DIO4, which is taken by ${late.name} in ${name}`,
    );
    const button = within(dialog).getByRole("button", { name: /^Replace/ });
    expect(button.getAttribute("aria-disabled")).toBe("true");
  });

  it("should say when the channels that stay use every port", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    await createFree(on, "t4");
    const names = Array.from({ length: 13 }, (_, i) => `c${i}`);
    const channels = await createChannels(...names);
    await createRead(
      on,
      old,
      channels.map((channel, i) => ({ port: `AIN${i}`, channel, range: 1 })),
    );
    const dialog = await openReplace(old);
    await within(dialog).findByText("1 channel does not fit the T4");
    within(dialog).getByText("No free port");
  });

  it("should offer no port when none fits, and name a task that cannot start", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    await createFree(on, "t4");
    const [tc] = await createChannels("tc");
    const read = await createRead(on, old, [
      { port: "AIN0", channel: tc, type: "thermocouple" },
    ]);
    const dialog = await openReplace(old);
    await within(dialog).findByText("1 channel does not fit the T4");
    within(dialog).getByText("A T4 reads no thermocouples");
    within(dialog).getByText("No port fits");
    within(dialog).getByText(`${read.name} has no channels on, so it cannot start.`);
    expect(within(dialog).queryByRole("button", { name: /^Port of/ })).toBeNull();
    await save(dialog);
    expect(await stored(read)).toEqual(["off"]);
  });

  it("should ask for nothing when every channel fits", async () => {
    const on = await createRack();
    const old = await createDevice(on, "t7", "dev1");
    await createFree(on, "t8");
    const [ch] = await createChannels("ch");
    const read = await createRead(on, old, [{ port: "AIN0", channel: ch }]);
    const dialog = await openReplace(old);
    await within(dialog).findByText("T8");
    await save(dialog);
    expect(await stored(read)).toEqual(["AIN0"]);
  });
});
