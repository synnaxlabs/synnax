// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ni, Synnax } from "@synnaxlabs/client";
import { createTestClient, RoleClients } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import {
  ConfigureMenuItem,
  createDeviceResource,
  createTestDevice,
  type CreateTestDeviceOptions,
  type MenuItemHandle,
  renderMenuItem,
  ReplaceMenuItem,
  setTestDeviceStatus,
} from "@/platform/device/testutil";
import { createSelection } from "@/platform/tree/testutil";

const client = createTestClient();
const roles = new RoleClients(client);

const createConnected = async (
  options: CreateTestDeviceOptions,
): Promise<ni.device.Device> => {
  const device = await createTestDevice(client, options);
  await setTestDeviceStatus(client, device);
  return device;
};

const renderItem = async (
  devices: ni.device.Device[],
  itemClient: Synnax = client,
): Promise<MenuItemHandle> =>
  await renderMenuItem(
    <ReplaceMenuItem
      selection={createSelection({
        ids: devices.map((d) => createDeviceResource(d).id),
      })}
    />,
    { client: itemClient },
  );

const openDialog = async (device: ni.device.Device): Promise<HTMLElement> => {
  await renderItem([device]);
  fireEvent.click(await screen.findByText("Replace device"));
  await screen.findByText(`Replace ${device.name}`);
  return screen.getByRole("dialog");
};

const findReplace = async (dialog: HTMLElement): Promise<HTMLElement> =>
  await within(dialog).findByRole("button", { name: /^Replace/ });

const resourceNameOf = async ({ key }: ni.device.Device): Promise<string> =>
  (await client.ni.devices.retrieve(key)).resourceName;

describe("ReplaceMenuItem", () => {
  it("should render nothing without permission to update the device", async () => {
    const dev = await createTestDevice(client);
    await renderItem([dev], await roles.get("Viewer"));
    expect(screen.queryByText("Replace device")).toBeNull();
  });

  it("should render nothing when more than one device is selected", async () => {
    const devices = [await createTestDevice(client), await createTestDevice(client)];
    const selection = createSelection({
      ids: devices.map((d) => createDeviceResource(d).id),
    });
    await renderMenuItem(
      <>
        <ConfigureMenuItem
          onConfigure={() => {}}
          selection={createSelection({
            ids: [
              createDeviceResource(
                await createTestDevice(client, { configured: false }),
              ).id,
            ],
          })}
        />
        <ReplaceMenuItem selection={selection} />
      </>,
      { client },
    );
    await screen.findByText("Configure");
    expect(screen.queryByText("Replace device")).toBeNull();
  });

  it("should replace the device with the one new device of its model", async () => {
    const old = await createTestDevice(client);
    const next = await createConnected({ configured: false, rack: old.rack });
    const dialog = await openDialog(old);
    expect(await within(dialog).findByText(next.name)).toBeTruthy();
    fireEvent.click(await findReplace(dialog));
    await waitFor(async () =>
      expect(await resourceNameOf(old)).toEqual(next.resourceName),
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  it("should list a new device once it connects", async () => {
    const old = await createTestDevice(client);
    const dialog = await openDialog(old);
    await within(dialog).findByText(/^No free device of this model is connected/);
    expect((await findReplace(dialog)).getAttribute("aria-disabled")).toBe("true");
    const next = await createConnected({ configured: false, rack: old.rack });
    expect(await within(dialog).findByText(next.name)).toBeTruthy();
    expect((await findReplace(dialog)).getAttribute("aria-disabled")).toBeNull();
  });

  it("should say that a device that is still connected comes back", async () => {
    const old = await createConnected({});
    const dialog = await openDialog(old);
    expect(
      await within(dialog).findByText(/old device is still connected/),
    ).toBeTruthy();
  });

  it("should offer a configured device, and say what it loses", async () => {
    const old = await createTestDevice(client);
    const next = await createConnected({ rack: old.rack });
    const dialog = await openDialog(old);
    fireEvent.click(await within(dialog).findByText("Select device"));
    expect((await findReplace(dialog)).getAttribute("aria-disabled")).toBe("true");
    fireEvent.click(await screen.findByRole("option", { name: new RegExp(next.name) }));
    await within(dialog).findByText(
      new RegExp(`The name and settings of ${next.name} go away`),
    );
    expect((await findReplace(dialog)).getAttribute("aria-disabled")).toBeNull();
  });

  it("should list the new devices first, then the rest, in order of name", async () => {
    const old = await createTestDevice(client);
    const prefix = uniqueName("daq");
    const names = [`${prefix}-9`, `${prefix}-10`, `${prefix}-1`, `${prefix}-2`];
    for (const i of [3, 1, 2, 0])
      await createConnected({ rack: old.rack, name: names[i], configured: i > 1 });
    const dialog = await openDialog(old);
    fireEvent.click(await within(dialog).findByText("Select device"));
    await waitFor(() =>
      expect(
        screen
          .getAllByRole("option")
          .map((o) => names.find((n) => o.textContent?.startsWith(n))),
      ).toEqual(names),
    );
  });

  it("should leave out a device that is off the network or on another rack", async () => {
    const old = await createTestDevice(client);
    const off = await createTestDevice(client, { rack: old.rack, configured: false });
    const away = await createConnected({ configured: false });
    const free = [
      await createConnected({ rack: old.rack, configured: false }),
      await createConnected({ rack: old.rack, configured: false }),
    ];
    const dialog = await openDialog(old);
    fireEvent.click(await within(dialog).findByText("Select device"));
    await waitFor(() => expect(screen.getAllByRole("option")).toHaveLength(2));
    for (const d of free)
      expect(screen.getByRole("option", { name: new RegExp(d.name) })).toBeTruthy();
    for (const d of [old, off, away])
      expect(screen.queryByRole("option", { name: new RegExp(d.name) })).toBeNull();
  });

  it("should leave out a device that a task uses", async () => {
    const old = await createTestDevice(client);
    const used = await createConnected({ rack: old.rack, name: uniqueName("used") });
    const free = await createConnected({ rack: old.rack, name: uniqueName("free") });
    const rack = await client.racks.retrieve({ key: old.rack });
    await rack.createTask({
      name: uniqueName("read"),
      type: "ni_analog_read",
      config: {
        channels: [{ type: "ai_voltage", key: "a", device: used.key, port: 0 }],
      },
    });
    const dialog = await openDialog(old);
    fireEvent.click(await within(dialog).findByText("Select device"));
    await screen.findByRole("option", { name: new RegExp(free.name) });
    expect(screen.queryByRole("option", { name: new RegExp(used.name) })).toBeNull();
  });
});
