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
  DataType,
  labjack,
  type ni,
  rack,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { id } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Task } from "@/app/task";
import { Tree } from "@/app/tree";
import { Device } from "@/feature/device";
import { findTreeRow, itemName, searchTree } from "@/platform/tree/testutil";
import {
  createConsoleWrapper,
  createTestClientWithGrants,
  getIconButton,
  uniqueToken,
} from "@/testutil";

const client = createTestClient();

const createLabJack = async (
  on: rack.Rack,
  name: string = uniqueName("daq"),
): Promise<labjack.device.Device> =>
  await client.labjack.devices.create({
    rack: on.key,
    name,
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model: "t7",
  });

/** Creates a task that reads the channel from a port of the device. */
const read = async (
  on: rack.Rack,
  device: labjack.device.Device,
  ch: channel.Channel,
  port: string,
): Promise<void> => {
  await on.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    config: {
      device: device.key,
      channels: [{ key: "a", type: "analog", port, channel: ch.key }],
    },
  });
};

/** Creates a task that reads the channel from the first port of the NI device. */
const readNI = async (
  on: rack.Rack,
  device: ni.device.Device,
  ch: channel.Channel,
): Promise<void> => {
  await on.createTask({
    name: uniqueName("read"),
    type: "ni_analog_read",
    config: {
      channels: [
        { key: "a", type: "ai_voltage", device: device.key, port: 0, channel: ch.key },
      ],
    },
  });
};

const createChannel = async (name: string): Promise<channel.Channel> =>
  await client.channels.create({ name, dataType: DataType.FLOAT32 });

const createRack = async (): Promise<rack.Rack> =>
  await client.racks.create({ name: uniqueName("rack") });

/** Renders the Devices toolbar and searches it. */
const search = async (term: string, as: Synnax = client): Promise<void> => {
  const { wrapper } = await createConsoleWrapper({ client: as });
  render(
    <Haul.Provider>
      <Task.Context>
        <Tree.Context>
          <div style={{ width: 400, height: 600 }}>{Device.TOOLBAR.content}</div>
        </Tree.Context>
      </Task.Context>
    </Haul.Provider>,
    { wrapper },
  );
  await screen.findByText("Devices");
  searchTree(term);
};

const lines = (): string[] =>
  screen.getAllByRole("treeitem").map(({ textContent }) => textContent);

/** Returns the depth of each line in the tree, from that of the first one. */
const levelsOf = async (...names: string[]): Promise<number[]> => {
  const levels: number[] = [];
  for (const name of names) {
    const line = await findTreeRow(itemName(name));
    levels.push(Number(line.getAttribute("aria-level")));
  }
  return levels.map((level) => level - levels[0]);
};

describe("search of the Devices toolbar", () => {
  it("should find a device by its name", async () => {
    const token = uniqueToken();
    const device = await createLabJack(await createRack(), `${token}_daq`);
    await search(token);
    await findTreeRow(itemName(device.name));
    expect(lines()).toHaveLength(1);
  });

  it("should find a channel by its name, with its port and its device", async () => {
    const token = uniqueToken();
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel(`${token}_pt`);
    await read(on, device, ch, "AIN3");
    await search(token);
    const line = await findTreeRow(itemName(ch.name));
    expect(await within(line).findByText(device.name)).toBeVisible();
    expect(within(line).getByText("AIN3")).toBeVisible();
    expect(lines()).toHaveLength(1);
  });

  it("should show a channel under each device that it comes from", async () => {
    const token = uniqueToken();
    const on = await createRack();
    const [left, right] = [await createLabJack(on), await createLabJack(on)];
    const ch = await createChannel(`${token}_pt`);
    await read(on, left, ch, "AIN3");
    await read(on, right, ch, "AIN5");
    await search(token);
    await waitFor(() => expect(lines()).toHaveLength(2));
    for (const { name } of [left, right])
      expect(await screen.findByText(name)).toBeVisible();
  });

  it("should place a found channel in its device and rack in the tree", async () => {
    const token = uniqueToken();
    const on = await createRack();
    const device = await createLabJack(on);
    const ch = await createChannel(`${token}_pt`);
    await read(on, device, ch, "AIN3");
    await search(token);
    await findTreeRow(itemName(ch.name));
    fireEvent.click(getIconButton(document.body, "tree-view"));
    expect(await levelsOf(on.name, device.name, ch.name)).toEqual([0, 1, 2]);
  });

  it("should place a found channel in the module and chassis of its device", async () => {
    const token = uniqueToken();
    const on = await createRack();
    const chassis = await client.ni.chassis.create({
      rack: on.key,
      name: uniqueName("chassis"),
      resourceName: id.create(),
      model: "cDAQ-9178",
    });
    const module = await client.ni.devices.create({
      rack: on.key,
      chassis: chassis.key,
      name: uniqueName("module"),
      resourceName: id.create(),
      model: "NI 9205",
    });
    const ch = await createChannel(`${token}_pt`);
    await readNI(on, module, ch);
    await search(token);
    await findTreeRow(itemName(ch.name));
    fireEvent.click(getIconButton(document.body, "tree-view"));
    expect(await levelsOf(on.name, chassis.name, module.name, ch.name)).toEqual([
      0, 1, 2, 3,
    ]);
  });

  it("should find the rest for a user who cannot read the devices of a channel", async () => {
    const token = uniqueToken();
    const on = await client.racks.create({ name: uniqueName(token) });
    await read(on, await createLabJack(on), await createChannel(`${token}_pt`), "AIN3");
    const limited = await createTestClientWithGrants(client, {
      retrieve: [
        Device.SCOPE_RESOURCE_ID,
        rack.TYPE_RESOURCE_ID,
        task.TYPE_RESOURCE_ID,
        channel.TYPE_RESOURCE_ID,
      ],
    });
    await search(token, limited);
    await waitFor(() => expect(lines()).toHaveLength(1));
    expect(lines()[0]).toContain(on.name);
  });

  it("should find a channel of a device behind many that no device has", async () => {
    const on = await createRack();
    const term = uniqueToken();
    const name = `${term}_of_a_device`;
    await read(on, await createLabJack(on), await createChannel(name), "AIN1");
    const plotted = await client.channels.create(
      Array.from({ length: 101 }, (_, i) => ({
        name: `${term}_${i}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      })),
    );
    const { key: project } = await client.projects.create({ name: uniqueName("p") });
    await client.logs.create({
      project,
      name: uniqueName("log"),
      channels: plotted.map(({ key }) => ({ channel: key })),
    });
    await search(term);
    expect(await findTreeRow(itemName(name))).toBeVisible();
  });

  it("should find a channel of a device behind 1000 others", async () => {
    const on = await createRack();
    // The Core lists LabJack devices before NI devices.
    const others = await client.labjack.devices.create(
      Array.from({ length: 1000 }, (_, i) => ({
        rack: on.key,
        name: uniqueName(`daq_${i}`),
        serial: Math.floor(Math.random() * 0xfffffffe) + 1,
        connection: "LJM_ctUSB" as const,
        model: "t7" as const,
      })),
    );
    onTestFinished(
      async () => await client.labjack.devices.delete(others.map(({ key }) => key)),
    );
    const device = await client.ni.devices.create({
      rack: on.key,
      name: uniqueName("module"),
      resourceName: id.create(),
      model: "NI 9205",
    });
    const token = uniqueToken();
    const ch = await createChannel(`${token}_pt`);
    await readNI(on, device, ch);
    await search(token);
    const line = await findTreeRow(itemName(ch.name));
    expect(await within(line).findByText(device.name)).toBeVisible();
  });

  it("should find no channel for a user who cannot read channels", async () => {
    const token = uniqueToken();
    const on = await createRack();
    const device = await createLabJack(on, `${token}_daq`);
    await read(on, device, await createChannel(`${token}_pt`), "AIN3");
    const limited = await createTestClientWithGrants(client, {
      retrieve: [
        Device.SCOPE_RESOURCE_ID,
        rack.TYPE_RESOURCE_ID,
        labjack.device.TYPE_RESOURCE_ID,
      ],
    });
    await search(token, limited);
    await findTreeRow(itemName(device.name));
    expect(lines()).toHaveLength(1);
  });
});
