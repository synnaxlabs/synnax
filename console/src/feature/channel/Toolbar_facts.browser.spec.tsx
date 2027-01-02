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
  connection,
  DataType,
  group,
  labjack,
  project,
  type rack,
  type resource,
  status,
  TimeStamp,
} from "@synnaxlabs/client";
import {
  createTestClient,
  holdRequests,
  requestsTo,
  spyOnSend,
  startRackHeartbeat,
} from "@synnaxlabs/client/testutil";
import { Synnax } from "@synnaxlabs/pluto";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { type PropsWithChildren, type ReactElement, useState } from "react";
import { describe, expect, it, onTestFinished } from "vitest";
import { userEvent } from "vitest/browser";

import { Channel } from "@/feature/channel";
import { createVirtualChannel } from "@/feature/channel/testutil";
import { Group } from "@/feature/group";
import { Group as PlatformGroup } from "@/platform/group";
import { createActiveState } from "@/platform/project/testutil";
import {
  findTreeRow,
  itemName,
  renderToolbar,
  searchTree,
} from "@/platform/tree/testutil";
import { Session } from "@/session";
import { uniqueToken, UNREACHABLE_STATUS } from "@/testutil";

const client = createTestClient();
const other = createTestClient();

const ITEMS = {
  ...Channel.TREE_ITEMS,
  ...Group.createTreeItems([Channel.GROUP_MEMBER]),
};

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
};

/** Connects its content to the Core until its button is clicked. */
const Connection = ({ children }: PropsWithChildren): ReactElement => {
  const [status, setStatus] = useState<connection.Status>(CONNECTED);
  return (
    <>
      <button onClick={() => setStatus(UNREACHABLE_STATUS)}>Lose the Core</button>
      <Synnax.TestProvider client={client} status={status}>
        {children}
      </Synnax.TestProvider>
    </>
  );
};

/** Renders the toolbar of a project at a width in pixels. Returns how to resize it. */
const renderAt = async (open: project.Project, width = 400) => {
  await renderToolbar(
    <Connection>
      <div data-testid="toolbar" style={{ width, height: 600 }}>
        {Channel.TOOLBAR.content}
      </div>
    </Connection>,
    {
      client,
      items: ITEMS,
      contextMenus: PlatformGroup.TREE_CONTEXT_MENUS,
      preloadedState: { [Session.Project.SLICE_NAME]: createActiveState(open) },
    },
  );
  await screen.findByText("Channels");
  return (next: number): void => {
    screen.getByTestId("toolbar").style.width = `${next}px`;
  };
};

const createProject = async (): Promise<project.Project> =>
  await client.projects.create({ name: uniqueName("stand") });

const createFolder = async (parent: resource.ID): Promise<group.Group> =>
  await client.groups.create({ name: uniqueName("folder"), scope: "channel", parent });

const createIn = async (
  folder: group.Group,
  name = uniqueName("ch"),
): Promise<channel.Channel> =>
  await client.channels.create({ name, dataType: DataType.FLOAT32, group: folder.key });

/** Creates a rack that stays alive, so the Core marks none of its devices lost. */
const createRack = async (): Promise<rack.Rack> => {
  const on = await client.racks.create({ name: uniqueName("rack") });
  onTestFinished(await startRackHeartbeat(client, on));
  return on;
};

const createDevice = async (
  on: rack.Rack,
  name = uniqueName("daq"),
): Promise<labjack.device.Device> =>
  await client.labjack.devices.create({
    rack: on.key,
    name,
    serial: Math.floor(Math.random() * 0xfffffffe) + 1,
    connection: "LJM_ctUSB",
    model: "t7",
  });

/** Creates a task that reads each channel on its port, and returns how to rewire it. */
const createReadTask = async (
  on: rack.Rack,
  device: labjack.device.Device,
  ports: [string, channel.Channel][],
) => {
  const configOf = (next: [string, channel.Channel][]) => ({
    device: device.key,
    channels: next.map(([port, { key }], i) => ({
      type: "analog",
      key: `${i}`,
      channel: key,
      port,
    })),
  });
  const { key, name } = await on.createTask({
    name: uniqueName("read"),
    type: "labjack_read",
    // A task uses only the channels of its own project.
    project: ports[0][1].project,
    config: configOf(ports),
  });
  return async (next: [string, channel.Channel][]): Promise<void> => {
    await client.tasks.configure({
      key,
      name,
      type: "labjack_read",
      project: ports[0][1].project,
      config: configOf(next),
    });
  };
};

const setDeviceStatus = async (
  { key, name, rack }: labjack.device.Device,
  variant: "success" | "warning" | "error",
  message: string,
): Promise<void> => {
  await client.statuses.set(
    status.create<typeof labjack.device.statusDetailsZ>({
      owner: labjack.device.resourceID(key),
      name,
      variant,
      message,
      details: { rack, device: key, connected: variant === "success" },
    }),
  );
};

/** A folder with one channel that a task reads from a port of a device. */
const createStand = async (deviceName?: string, channelName?: string) => {
  const open = await createProject();
  const folder = await createFolder(project.resourceID(open.key));
  const ch = await createIn(folder, channelName);
  const on = await createRack();
  const device = await createDevice(on, deviceName);
  const rewire = await createReadTask(on, device, [["AIN2", ch]]);
  return { open, folder, ch, on, device, rewire };
};

const openFolder = async ({ name }: group.Group): Promise<void> => {
  fireEvent.click(await findTreeRow(name));
};

const textOf = async ({ name }: { name: string }): Promise<string> =>
  (await findTreeRow(name)).textContent;

const expectLine = async (line: { name: string }, end: string): Promise<void> =>
  await waitFor(async () => expect(await textOf(line)).toBe(`${line.name}${end}`), {
    timeout: 5000,
  });

const openDisplay = async (): Promise<void> => {
  fireEvent.click(await screen.findByRole("button", { name: "Show and hide" }));
  await screen.findByRole("menuitemcheckbox", { name: "Device" });
};

const factItem = (name: string): HTMLElement =>
  screen.getByRole("menuitemcheckbox", { name });

describe("channel/Toolbar lines", () => {
  it("should show the device, the port, and the newest value of a channel", async () => {
    const { open, folder, ch, device, rewire } = await createStand();
    const time = TimeStamp.now();
    await client.write(time, ch.key, 42.25, { time });
    await renderAt(open);
    await openFolder(folder);
    await expectLine(ch, `${device.name}AIN242.3`);
    await rewire([["AIN7", ch]]);
    await expectLine(ch, `${device.name}AIN742.3`);
  });

  it("should give the device and the port one tooltip", async () => {
    const { open, folder, ch, device } = await createStand();
    await renderAt(open);
    await openFolder(folder);
    await expectLine(ch, `${device.name}AIN2`);
    await act(async () => await userEvent.hover(screen.getByText("AIN2")));
    expect(await screen.findByText(`${device.name} AIN2`)).toBeVisible();
  });

  it("should count the devices of a channel that several tasks read", async () => {
    const { open, folder, ch, on, device } = await createStand();
    await createReadTask(on, await createDevice(on), [["AIN0", ch]]);
    await renderAt(open);
    await openFolder(folder);
    await expectLine(ch, "2 devices");
    expect(screen.queryByText(device.name)).toBeNull();
  });

  it("should show an icon in place of a value on a virtual channel", async () => {
    const open = await createProject();
    const ch = await createVirtualChannel(client, open.key);
    await renderAt(open);
    const line = await findTreeRow(ch.name);
    await waitFor(() =>
      expect(line.querySelector(".lyra-icon--virtual")).not.toBeNull(),
    );
    expect(line.textContent).toBe(ch.name);
  });

  it("should show only the value of a channel that a search finds", async () => {
    const token = uniqueToken();
    const { open, ch } = await createStand(undefined, `${token}_flow`);
    const time = TimeStamp.now();
    await client.write(time, ch.key, 42.25, { time });
    await renderAt(open);
    searchTree(token);
    const hit = await findTreeRow(itemName(ch.name));
    await waitFor(() => expect(hit.textContent).toContain("42.3"), { timeout: 5000 });
    expect(within(hit).queryByText("AIN2")).toBeNull();
  });

  it("should show the device and the port that a search finds a channel by", async () => {
    const { open, folder, ch, device } = await createStand();
    await renderAt(open);
    searchTree(`${device.name} ain2`);
    const hit = await findTreeRow(itemName(ch.name));
    await waitFor(() => expect(hit.textContent).toContain(`${device.name} AIN2`), {
      timeout: 5000,
    });
    expect(within(hit).queryByText(folder.name)).toBeNull();
  });

  it("should list a folder and its places with one request", async () => {
    const open = await createProject();
    const folder = await createFolder(project.resourceID(open.key));
    const on = await createRack();
    const device = await createDevice(on);
    const ports: [string, channel.Channel][] = [];
    for (let i = 0; i < 10; i++) ports.push([`AIN${i}`, await createIn(folder)]);
    await createReadTask(on, device, ports);
    await renderAt(open);
    await findTreeRow(folder.name);
    const send = spyOnSend(client);
    onTestFinished(() => send.mockRestore());
    await openFolder(folder);
    for (const [port, ch] of ports) await expectLine(ch, `${device.name}${port}`);
    const keys = ports.map(([, { key }]) => key);
    const reads = (
      requestsTo(send, "/channel/retrieve") as channel.RetrieveRequest[]
    ).map(({ where, includeUses }) => ({
      text: JSON.stringify(where) ?? "",
      includeUses,
    }));
    const listings = reads.filter(({ text }) => text.includes(folder.key));
    expect(listings).toEqual([expect.objectContaining({ includeUses: true })]);
    // A late signal of the task can make the client ask again, for all lines at once.
    const perLine = reads.filter(({ text }) => {
      const count = keys.filter((key) => text.includes(`${key}`)).length;
      return count > 0 && count < keys.length;
    });
    expect(perLine).toHaveLength(0);
  });
});

describe("channel/Toolbar show and hide", () => {
  it("should hide and show each fact on its own, and keep the menu open", async () => {
    const { open, folder, ch, device } = await createStand();
    const time = TimeStamp.now();
    await client.write(time, ch.key, 42.25, { time });
    await renderAt(open);
    await openFolder(folder);
    await expectLine(ch, `${device.name}AIN242.3`);
    await openDisplay();
    expect(factItem("Port")).toHaveAttribute("aria-checked", "true");
    fireEvent.click(factItem("Port"));
    await expectLine(ch, `${device.name}42.3`);
    expect(factItem("Port")).toHaveAttribute("aria-checked", "false");
    fireEvent.click(factItem("Device"));
    await expectLine(ch, "42.3");
    fireEvent.click(factItem("Value"));
    await expectLine(ch, "");
    fireEvent.click(factItem("Port"));
    await expectLine(ch, "AIN2");
  });

  it("should read no value while the value is hidden", async () => {
    const { open, folder, ch, device } = await createStand();
    const time = TimeStamp.now();
    await client.write(time, ch.key, 42.25, { time });
    await renderAt(open);
    await openFolder(folder);
    await expectLine(ch, `${device.name}AIN242.3`);
    await openDisplay();
    fireEvent.click(factItem("Value"));
    await expectLine(ch, `${device.name}AIN2`);
    await client.write(TimeStamp.now(), ch.key, 7.5, { time: TimeStamp.now() });
    fireEvent.click(factItem("Value"));
    await expectLine(ch, `${device.name}AIN27.50`);
  });

  it("should give the focus back to the eye when Escape closes the menu", async () => {
    const { open } = await createStand();
    await renderAt(open);
    await openDisplay();
    factItem("Port").focus();
    await act(async () => await userEvent.keyboard("{Escape}"));
    await waitFor(() => expect(screen.queryByRole("menuitemcheckbox")).toBeNull());
    expect(screen.getByRole("button", { name: "Show and hide" })).toHaveFocus();
  });
});

describe("channel/Toolbar widths", () => {
  it("should give up the device, then the value, then the port", async () => {
    const { open, folder, ch, device } = await createStand(undefined, "ox_pt");
    const time = TimeStamp.now();
    await client.write(time, ch.key, 42.25, { time });
    const resize = await renderAt(open);
    await openFolder(folder);
    await expectLine(ch, `${device.name}AIN242.3`);
    const line = within(await findTreeRow(ch.name));
    const shown = (): string[] =>
      [device.name, "42.3", "AIN2"].filter((text) => {
        const el = line.getByText(text);
        return el.checkVisibility();
      });
    await expect.poll(shown).toEqual([device.name, "42.3", "AIN2"]);
    resize(290);
    await expect.poll(shown).toEqual(["42.3", "AIN2"]);
    resize(230);
    await expect.poll(shown).toEqual(["AIN2"]);
    resize(185);
    await expect.poll(shown).toEqual([]);
  });

  it("should keep the whole name of a channel beside a long device name", async () => {
    const { open, folder, ch, device } = await createStand(
      `North wall vibration and strain card ${uniqueName("n")}`,
      "pump_inlet_temperature",
    );
    await renderAt(open, 360);
    await openFolder(folder);
    await expectLine(ch, `${device.name}AIN2`);
    const line = await findTreeRow(ch.name);
    const name = within(line).getByText(ch.name);
    const port = within(line).getByText("AIN2");
    expect(name.scrollWidth).toBeLessThanOrEqual(name.clientWidth);
    expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(
      port.getBoundingClientRect().left,
    );
    expect(port.getBoundingClientRect().right).toBeLessThanOrEqual(
      line.getBoundingClientRect().right,
    );
  });

  it("should cut the start of a long address, never the name", async () => {
    const open = await createProject();
    const folder = await createFolder(project.resourceID(open.key));
    const ch = await createIn(folder, "return_temperature");
    const on = await createRack();
    const server = await client.opcua.servers.create({
      rack: on.key,
      name: uniqueName("opcua"),
      connection: { endpoint: "opc.tcp://localhost:4840" },
    });
    const nodeId = "ns=4;s=Skid.Application.GVL.CoolingLoop1.ReturnTemperature";
    await on.createTask({
      name: uniqueName("read"),
      type: "opc_read",
      project: ch.project,
      config: {
        device: server.key,
        channels: [{ key: "a", channel: ch.key, nodeId, dataType: "float32" }],
      },
    });
    await renderAt(open);
    await openFolder(folder);
    await expectLine(ch, `${server.name}${nodeId}`);
    const line = await findTreeRow(ch.name);
    const name = within(line).getByText(ch.name);
    const address = within(line).getByText(nodeId);
    const box = address.parentElement!.getBoundingClientRect();
    expect(name.scrollWidth).toBeLessThanOrEqual(name.clientWidth);
    expect(name.getBoundingClientRect().right).toBeLessThanOrEqual(box.left);
    expect(box.right).toBeLessThanOrEqual(line.getBoundingClientRect().right);
    expect(address.getBoundingClientRect().left).toBeLessThan(box.left);
    expect(address.getBoundingClientRect().right).toBeLessThanOrEqual(box.right + 1);
  });
});

describe("channel/Toolbar folders", () => {
  it("should count the channels in a folder and in the folders under it", async () => {
    const open = await createProject();
    const outer = await createFolder(project.resourceID(open.key));
    const inner = await createFolder(group.resourceID(outer.key));
    await createIn(inner);
    const ch = await createIn(outer);
    await renderAt(open);
    await expectLine(outer, "2");
    await other.channels.delete(ch.key);
    await expectLine(outer, "1");
    await openFolder(outer);
    await expectLine(inner, "1");
  });

  it("should point out a folder whose device has a problem until it ends", async () => {
    const { open, folder, ch, device } = await createStand();
    await renderAt(open);
    await expectLine(folder, "1");
    const dot = async (): Promise<Element | null> =>
      (await findTreeRow(folder.name)).querySelector(".lyra-status-indicator__core");
    expect(await dot()).toBeNull();
    await setDeviceStatus(device, "warning", "Device disconnected");
    await waitFor(async () => expect(await dot()).not.toBeNull());
    await openFolder(folder);
    await expectLine(ch, `${device.name}AIN2`);
    const colorOf = (text: string): string =>
      getComputedStyle(screen.getByText(text)).color;
    const warned = colorOf(device.name);
    await act(async () => await userEvent.hover(screen.getByText("AIN2")));
    expect(
      await screen.findByText(`${device.name} AIN2: Device disconnected`),
    ).toBeVisible();
    await setDeviceStatus(device, "success", "Device connected");
    await waitFor(async () => expect(await dot()).toBeNull());
    expect(colorOf(device.name)).not.toBe(warned);
  });

  it("should keep one problem in view while it looks up the next", async () => {
    const { open, folder, on, device } = await createStand();
    const second = await createFolder(project.resourceID(open.key));
    const spare = await createDevice(on);
    await createReadTask(on, spare, [["AIN0", await createIn(second)]]);
    await setDeviceStatus(device, "warning", "Device disconnected");
    await renderAt(open);
    const dot = async ({ name }: group.Group): Promise<Element | null> =>
      (await findTreeRow(name)).querySelector(".lyra-status-indicator__core");
    await waitFor(async () => expect(await dot(folder)).not.toBeNull());
    const { release, sent } = holdRequests(
      client,
      (target, req) =>
        target === "/channel/retrieve" && JSON.stringify(req).includes(spare.key),
    );
    await setDeviceStatus(spare, "error", "Device lost");
    await waitFor(() => expect(sent()).toBeGreaterThan(0));
    expect(await dot(folder)).not.toBeNull();
    expect(await dot(second)).toBeNull();
    release();
    await waitFor(async () => expect(await dot(second)).not.toBeNull());
    expect(await dot(folder)).not.toBeNull();
  });

  it("should show no problem while the Core is out of reach", async () => {
    const { open, folder, device } = await createStand();
    await setDeviceStatus(device, "warning", "Device disconnected");
    await renderAt(open);
    const dot = async (): Promise<Element | null> =>
      (await findTreeRow(folder.name)).querySelector(".lyra-status-indicator__core");
    await waitFor(async () => expect(await dot()).not.toBeNull());
    fireEvent.click(screen.getByText("Lose the Core"));
    await waitFor(async () => expect(await dot()).toBeNull());
  });
});
