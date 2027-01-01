// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ni } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { id, uuid } from "@synnaxlabs/x";
import { assertDefined, expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { createElement, type ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { NI } from "@/feature/ni";
import { createHardware, createTypedNIDevice } from "@/feature/ni/task/testutil";
import { Device } from "@/platform/device";
import { setTestDeviceStatus } from "@/platform/device/testutil";
import { findLastButton } from "@/platform/modals/testutil";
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
import { CaptureStatuses } from "@/testutil";

const client = createTestClient();

describe("NI device tree item", async () => {
  const rack = await client.racks.create({ name: uniqueName("ni_rack") });
  const renderRackTree = async (extra?: ReactNode): Promise<void> => {
    await renderLiveTree({
      client,
      root: HOST_ID,
      items: {
        ...createHostItems((c) => [
          Tree.createSource(
            c.ni.devices,
            { where: { rack: { eq: rack.key } } },
            Tree.toResource("ni_device"),
          ),
        ]),
        ...NI.TREE_ITEMS,
      },
      extra,
    });
  };

  const renderDeviceTree = async (identifier?: string): Promise<string> => {
    const name = uniqueName("ni_dev");
    await client.ni.devices.create({
      rack: rack.key,
      name,
      resourceName: id.create(),
      model: "PXIe-4300",
      identifier,
    });
    await renderRackTree();
    return name;
  };

  const renderDeviceMenu = async ({ key, name }: ni.device.Device): Promise<void> => {
    const { ContextMenu } = NI.TREE_ITEMS.ni_device;
    if (ContextMenu == null) throw new Error("no device menu");
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: [createResource(ni.device.resourceID(key), name)],
      rootID: Device.SCOPE_RESOURCE_ID,
      parentID: { type: "rack", key: String(rack.key) },
    });
  };

  it("should replace the device from the context menu", async () => {
    const name = await renderDeviceTree("dev1");
    const next = await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_new"),
      resourceName: id.create(),
      model: "PXIe-4300",
    });
    await setTestDeviceStatus(client, next);
    await openTreeRowContextMenu(name);
    fireEvent.click(await screen.findByText("Replace device"));
    const dialog = await screen.findByRole("dialog");
    await within(dialog).findByText(next.name);
    fireEvent.click(within(dialog).getByRole("button", { name: /^Replace/ }));
    await waitFor(async () => {
      const [dev] = await client.ni.devices.retrieve({ where: { name: { eq: name } } });
      expect(dev.resourceName).toBe(next.resourceName);
    });
  });

  it("should list the channels that do not fit another model", async () => {
    const old = await createTypedNIDevice(client, rack.key);
    const { analogInputs, ...hardware } = createHardware();
    const next = await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_new"),
      resourceName: id.create(),
      model: "SMALL",
      hardware: { ...hardware, analogInputs: analogInputs.slice(0, 8) },
    });
    await setTestDeviceStatus(client, next);
    const [fits, high] = await client.channels.create(
      ["fits", "high"].map((name) => ({
        name: uniqueName(name).replaceAll("-", "_"),
        dataType: "float32",
        virtual: true,
      })),
    );
    const { key } = await rack.createTask({
      name: uniqueName("read"),
      type: "ni_analog_read",
      config: {
        channels: [
          { key: "a", type: "ai_voltage", device: old.key, port: 0, channel: fits.key },
          { key: "b", type: "ai_voltage", device: old.key, port: 9, channel: high.key },
        ],
      },
    });
    await renderDeviceMenu(old);
    fireEvent.click(await screen.findByText("Replace device"));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /^New device/ }));
    fireEvent.click(await screen.findByRole("option", { name: new RegExp(next.name) }));
    await within(dialog).findByText("1 channel does not fit the SMALL");
    within(dialog).getByText("The device has no port ai9");
    fireEvent.click(
      within(dialog).getByRole("button", { name: `Port of ${high.name}` }),
    );
    fireEvent.click(await screen.findByRole("option", { name: "ai1" }));
    const button = within(dialog).getByRole("button", { name: /^Replace/ });
    await waitFor(() => expect(button.getAttribute("aria-disabled")).toBeNull());
    fireEvent.click(button);
    await waitFor(async () => {
      const { config } = await client.tasks.retrieve({ key });
      expect(config).toMatchObject({
        channels: [
          { port: 0, disabled: false },
          { port: 1, disabled: false },
        ],
      });
    });
    expect((await client.ni.devices.retrieve(old.key)).model).toBe("SMALL");
  });

  it("should refuse another model until its ports are known", async () => {
    const old = await createTypedNIDevice(client, rack.key);
    const next = await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_unread"),
      resourceName: id.create(),
      model: "UNREAD",
    });
    await setTestDeviceStatus(client, next);
    await renderDeviceMenu(old);
    fireEvent.click(await screen.findByText("Replace device"));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: /^New device/ }));
    fireEvent.click(await screen.findByRole("option", { name: new RegExp(next.name) }));
    await within(dialog).findByText(
      "The ports of the device are not known yet: try again after the next scan",
    );
    expect(
      within(dialog)
        .getByRole("button", { name: /^Replace/ })
        .getAttribute("aria-disabled"),
    ).toBe("true");
  });

  it("should list the device on the rack", async () => {
    const name = await renderDeviceTree();
    expect(await findTreeRow(name)).not.toBeNull();
  });

  it("should show a rename from another client", async () => {
    const name = await renderDeviceTree();
    await findTreeRow(name);
    const [dev] = await client.ni.devices.retrieve({
      where: { name: { eq: name } },
    });
    const renamed = uniqueName("renamed");
    await createTestClient().ni.devices.dispatch(
      dev.key,
      ni.device.set({ path: ["name"], value: renamed }),
    );
    await waitFor(async () => expect(await findTreeRow(renamed)).not.toBeNull());
  });

  it("should offer the NI tasks from the context menu", async () => {
    const name = await renderDeviceTree("dev1");
    await openTreeRowContextMenu(name);
    await screen.findByText("Create analog read task");
    for (const label of [
      "Create analog write task",
      "Create counter read task",
      "Create digital read task",
      "Create digital write task",
    ])
      expect(screen.getByText(label)).toBeTruthy();
  });

  it("should configure an unconfigured device before it creates a task", async () => {
    const name = await renderDeviceTree();
    await openTreeRowContextMenu(name);
    fireEvent.click(await screen.findByText("Create analog read task"));
    expect(await screen.findByDisplayValue(name)).toBeTruthy();
  });

  it("should open the configure form from Configure", async () => {
    const name = await renderDeviceTree();
    await openTreeRowContextMenu(name);
    fireEvent.click(await screen.findByText("Configure"));
    expect(await screen.findByDisplayValue(name)).toBeTruthy();
  });

  const createDevice = async (rackKey: number): Promise<ni.device.Device> =>
    await client.ni.devices.create({
      rack: rackKey,
      name: uniqueName("ni_dev"),
      resourceName: id.create(),
      alias: uniqueName("cDAQ1Mod"),
      model: "NI 9205",
    });

  const renderMenuFor = async (devices: ni.device.Device[]): Promise<void> => {
    const { ContextMenu } = NI.TREE_ITEMS.ni_device;
    assertDefined(ContextMenu);
    await renderTreeContextMenu(ContextMenu, {
      client,
      resources: devices.map((d) =>
        createResource(ni.device.resourceID(d.key), d.name),
      ),
    });
  };

  it("should offer only the read tasks for several devices on one rack", async () => {
    await renderMenuFor([await createDevice(rack.key), await createDevice(rack.key)]);
    await screen.findByText("Create analog read task");
    expect(screen.getByText("Create counter read task")).toBeTruthy();
    expect(screen.queryByText("Create analog write task")).toBeNull();
    expect(screen.queryByText("Create digital read task")).toBeNull();
  });

  it("should offer no task for devices on two racks", async () => {
    const other = await client.racks.create({ name: uniqueName("ni_rack") });
    await renderMenuFor([await createDevice(rack.key), await createDevice(other.key)]);
    await screen.findByText("Delete");
    expect(screen.queryByText("Create analog read task")).toBeNull();
  });

  it("should give each unconfigured device its own identifier", async () => {
    const devices = [await createDevice(rack.key), await createDevice(rack.key)];
    await renderMenuFor(devices);
    fireEvent.click(await screen.findByText("Create analog read task"));
    await waitFor(async () => {
      const ids = (await client.ni.devices.retrieve(devices.map((d) => d.key))).map(
        (d) => d.identifier,
      );
      expect(ids.every((i) => i != null)).toBe(true);
      expect(new Set(ids).size).toBe(2);
    });
  });

  it("should delete the device after the user confirms", async () => {
    const name = await renderDeviceTree();
    await openTreeRowContextMenu(name);
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${name}?`);
    fireEvent.click(findLastButton("Delete"));
    await waitFor(async () =>
      expect(
        await client.ni.devices.retrieve({ where: { name: { eq: name } } }),
      ).toHaveLength(0),
    );
  });

  it("should report a delete that a task config refuses", async () => {
    const dev = await createTypedNIDevice(client, rack.key);
    const tsk = await rack.createTask(
      {
        name: uniqueName("read"),
        type: NI.Task.ANALOG_READ_TYPE,
        config: NI.Task.ANALOG_READ_SCHEMAS.config.parse({
          channels: [{ ...NI.Task.createAIChannel(), device: dev.key, port: 0 }],
        }),
      },
      NI.Task.ANALOG_READ_SCHEMAS,
    );
    let statuses: Status.NotificationSpec[] = [];
    await renderRackTree(
      createElement(CaptureStatuses, { onStatuses: (s) => (statuses = s) }),
    );
    await openTreeRowContextMenu(dev.name);
    fireEvent.click(await screen.findByText("Delete"));
    await screen.findByText(`Are you sure you want to delete ${dev.name}?`);
    fireEvent.click(findLastButton("Delete"));
    await waitFor(() =>
      expect(statuses).toContainEqual(
        expect.objectContaining({
          message: "Failed to delete NI device",
          description: `Cannot delete ni_device ${dev.name} because task ${tsk.name} uses it`,
        }),
      ),
    );
    expect((await client.ni.devices.retrieve(dev.key)).key).toBe(dev.key);
  });

  it("should preview a dragged device with its type name", () => {
    const key = uuid.create();
    render(
      NI.TREE_ITEMS.ni_device.haulPreview({
        resource: createResource(ni.device.resourceID(key), "Device A"),
        client,
        count: 1,
        resolveColor: () => undefined,
      }),
    );
    expect(screen.getByText("Device A")).toBeTruthy();
    expect(screen.getByText("NI device")).toBeTruthy();
  });

  describe("group selection", () => {
    const renderGroupMenu = async (d: ni.device.Device): Promise<void> => {
      const { ContextMenu } = NI.TREE_ITEMS.ni_device;
      assertDefined(ContextMenu);
      await renderTreeContextMenu(ContextMenu, {
        client,
        resources: [createResource(ni.device.resourceID(d.key), d.name)],
        rootID: Device.SCOPE_RESOURCE_ID,
        parentID: { type: "rack", key: String(rack.key) },
      });
    };

    it("should offer to group a device that no chassis holds", async () => {
      await renderGroupMenu(await createDevice(rack.key));
      expect(await screen.findByText("Move to new folder")).toBeTruthy();
    });

    it("should not offer to group a module that a chassis holds", async () => {
      const chassis = await client.ni.chassis.create({
        rack: rack.key,
        name: uniqueName("ni_chassis"),
        resourceName: id.create(),
        model: "cDAQ-9178",
      });
      const module = await client.ni.devices.create({
        rack: rack.key,
        chassis: chassis.key,
        name: uniqueName("ni_mod"),
        resourceName: id.create(),
        model: "NI 9205",
      });
      await renderGroupMenu(module);
      await screen.findByText("Rename");
      await expectAlways(() =>
        expect(screen.queryByText("Move to new folder")).toBeNull(),
      );
    });
  });

  it("should list a device in its group", async () => {
    const g = await client.groups.create({
      parent: { type: "rack", key: String(rack.key) },
      name: uniqueName("group"),
    });
    const dev = await client.ni.devices.create({
      rack: rack.key,
      name: uniqueName("ni_dev"),
      resourceName: id.create(),
      model: "PXIe-4300",
      group: g.key,
    });
    const children = NI.GROUP_MEMBER.children(client, g.key);
    const { resources } = await children.retrieve();
    expect(resources.map(({ name }) => name)).toEqual([dev.name]);
  });
});
