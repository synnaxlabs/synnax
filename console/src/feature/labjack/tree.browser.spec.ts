// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { labjack, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { LabJack } from "@/feature/labjack";
import { Device } from "@/platform/device";
import { Tree } from "@/platform/tree";
import {
  createHostItems,
  createResource,
  findTreeRow,
  HOST_ID,
  openTreeRowContextMenu,
  renderLiveTree,
  renderTreeContextMenu,
} from "@/platform/tree/testutil";

const client = createTestClient();

describe("LabJack device tree item", async () => {
  const rack = await client.racks.create({ name: uniqueName("labjack_rack") });
  let serial = rack.key * 10;
  const renderDeviceTree = async (identifier = ""): Promise<string> => {
    const name = uniqueName("labjack_dev");
    await client.labjack.devices.create({
      rack: rack.key,
      name,
      serial: (serial += 1),
      connection: "LJM_ctUSB",
      model: "t7",
      identifier,
    });
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.labjack.devices,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("labjack_device"),
          ),
        ]),
        ...LabJack.TREE_ITEMS,
      },
    });
    return name;
  };

  it("should list the device on the rack", async () => {
    const name = await renderDeviceTree();
    expect(await findTreeRow(name)).not.toBeNull();
  });

  it("should show the connection of the device as its location", async () => {
    const name = await renderDeviceTree();
    const row = await findTreeRow(name);
    await waitFor(() => expect(row.textContent).toContain("LJM_ctUSB"));
  });

  it("should show a rename from another client", async () => {
    const name = await renderDeviceTree();
    await findTreeRow(name);
    const [dev] = await client.labjack.devices.retrieve({
      where: { name: { eq: name } },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().labjack.devices.dispatch(
      dev.key,
      labjack.device.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should open the typed configure form from the context menu", async () => {
    const name = await renderDeviceTree();
    await openTreeRowContextMenu(name);
    expect(screen.queryByText("Change identifier")).toBeNull();
    fireEvent.click(await screen.findByText("Configure"));
    expect(await screen.findByDisplayValue(name)).toBeTruthy();
  });

  it("should offer to change the identifier of a configured device", async () => {
    const name = await renderDeviceTree("dev1");
    await openTreeRowContextMenu(name);
    await screen.findByText("Change identifier");
    expect(screen.queryByText("Configure")).toBeNull();
  });

  it("should replace the device from the context menu", async () => {
    const name = await renderDeviceTree("dev1");
    const next = await client.labjack.devices.create({
      rack: rack.key,
      name: uniqueName("labjack_new"),
      serial: (serial += 1),
      connection: "LJM_ctUSB",
      model: "t7",
    });
    await client.statuses.set(
      status.create<typeof labjack.device.statusDetailsZ>({
        owner: labjack.device.resourceID(next.key),
        name: next.name,
        variant: "success",
        message: "Device present",
        details: { rack: rack.key, device: next.key, connected: true },
      }),
    );
    await openTreeRowContextMenu(name);
    fireEvent.click(await screen.findByText("Replace device"));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText(next.name);
    fireEvent.click(within(dialog).getByRole("button", { name: /^Replace/ }));
    await waitFor(async () => {
      const [dev] = await client.labjack.devices.retrieve({
        where: { name: { eq: name } },
      });
      expect(dev.serial).toBe(next.serial);
    });
  });

  it("should offer read and write tasks from the context menu", async () => {
    const name = await renderDeviceTree("dev1");
    await openTreeRowContextMenu(name);
    await screen.findByText("Create read task");
    expect(screen.getByText("Create write task")).toBeTruthy();
  });

  it("should configure an unconfigured device before it creates a task", async () => {
    const name = await renderDeviceTree();
    await openTreeRowContextMenu(name);
    fireEvent.click(await screen.findByText("Create read task"));
    expect(await screen.findByDisplayValue(name)).toBeTruthy();
  });

  it("should preview a dragged device with its type name", () => {
    const key = uuid.create();
    render(
      LabJack.TREE_ITEMS.labjack_device.haulPreview({
        resource: createResource(labjack.device.resourceID(key), "Device A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Device A")).toBeTruthy();
    expect(screen.getByText("LabJack device")).toBeTruthy();
  });

  it("should offer to group a device", async () => {
    const created = await client.labjack.devices.create({
      rack: rack.key,
      name: uniqueName("labjack_dev"),
      serial: (serial += 1),
      connection: "LJM_ctUSB",
      model: "t7",
      identifier: "",
    });
    const { ContextMenu } = LabJack.TREE_ITEMS.labjack_device;
    if (ContextMenu == null) throw new Error("no device menu");
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(labjack.device.resourceID(created.key), created.name)],
      rootID: Device.SCOPE_RESOURCE_ID,
      parentID: { type: "rack", key: String(rack.key) },
    });
    expect(await screen.findByText("Move to new folder")).toBeTruthy();
  });

  it("should list a device in its group", async () => {
    const g = await client.groups.create({
      parent: { type: "rack", key: String(rack.key) },
      name: uniqueName("group"),
    });
    const created = await client.labjack.devices.create({
      rack: rack.key,
      name: uniqueName("labjack_dev"),
      serial: (serial += 1),
      connection: "LJM_ctUSB",
      model: "t7",
      identifier: "",
      group: g.key,
    });
    const children = LabJack.GROUP_MEMBER.children(client, g.key);
    const { resources } = await children.retrieve();
    expect(resources.map(({ name }) => name)).toEqual([created.name]);
  });
});
