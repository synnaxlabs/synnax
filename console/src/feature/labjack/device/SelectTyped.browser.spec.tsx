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
import { Form } from "@synnaxlabs/lyra/form";
import { deep } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { LabJack } from "@/feature/labjack";
import { Device } from "@/platform/device";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { findDialogTrigger } from "@/testutil";

const path = deep.path<{ rack: number }>();

const client = createTestClient();

const RackProbe = (): ReactElement => {
  const value = Form.useFieldValue(path.rack, { optional: true });
  return <div>{`rack:${value ?? "none"}`}</div>;
};
RackProbe.displayName = "RackProbe";

const renderSelect = async (onConfigure: (key: string) => void) =>
  await renderWithDeviceForm(
    <>
      <Device.Select
        make={LabJack.Device.MAKE}
        icon={LabJack.Device.HARDWARE.icon}
        onConfigure={onConfigure}
        source={LabJack.Device.TYPED_SOURCE}
      />
      <RackProbe />
    </>,
    { deviceKey: "", client },
  );

// Other specs share the Core, so the first page of the list can leave the device out.
// The search answer replaces the rows of the first page, so a row found before it lands
// can be detached and miss a click.
const search = async (name: string): Promise<void> => {
  fireEvent.click(await findDialogTrigger());
  const field = await screen.findByPlaceholderText("Search LabJack devices...");
  fireEvent.change(field, { target: { value: name } });
  await waitFor(() => {
    const options = within(screen.getByRole("listbox")).queryAllByRole("option");
    if (options.length === 0 || options.some((o) => !o.textContent?.includes(name)))
      throw new Error(`the search for ${name} has not answered`);
  });
};

describe("LabJack.Device.TYPED_SOURCE", async () => {
  const rack = await client.racks.create({ name: uniqueName("labjack_rack") });
  const create = async (identifier: string) =>
    await client.labjack.devices.create({
      rack: rack.key,
      name: uniqueName("labjack_dev"),
      serial: Math.floor(Math.random() * 400_000) * 10_000 + 3,
      connection: "LJM_ctUSB",
      model: "t7",
      ports: { model: "t7" },
      identifier,
    });
  // The first page then holds a device that no search matches, so search can tell the
  // first page from the answer.
  await create("");

  it("should set the rack and open the configure form for a device without an identifier", async () => {
    const dev = await create("");
    const onConfigure = vi.fn();
    await renderSelect(onConfigure);
    await search(dev.name);
    fireEvent.click(await screen.findByText(dev.name));
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    await waitFor(() => expect(onConfigure).toHaveBeenCalledWith(dev.key));
  });

  it("should set the rack and skip the configure form for a configured device", async () => {
    const dev = await create("t7_1");
    const onConfigure = vi.fn();
    await renderSelect(onConfigure);
    await search(dev.name);
    fireEvent.click(await screen.findByText(dev.name));
    await waitFor(() => expect(screen.getByText(`rack:${rack.key}`)).toBeTruthy());
    expect((await findDialogTrigger()).textContent).toContain(dev.name);
    expect(onConfigure).not.toHaveBeenCalled();
  });

  it("should prompt to select a device when a typed device exists", async () => {
    await create("t7_3");
    await renderWithDeviceForm(
      <Device.NoneSelected
        make={LabJack.Device.MAKE}
        emptyContent="No LabJack devices connected"
        connect={{ title: "LabJack", open: vi.fn() }}
        source={LabJack.Device.TYPED_NONE_SELECTED_SOURCE}
        onConfigure={vi.fn()}
      />,
      { deviceKey: "", client },
    );
    await screen.findByText("No device selected");
  });

  it("should badge the selected device from its connected flag", async () => {
    const dev = await create("t7_2");
    await renderSelect(vi.fn());
    await search(dev.name);
    fireEvent.click(await screen.findByText(dev.name));
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Disconnected"),
    );
    await client.statuses.set(
      status.create<typeof labjack.device.statusDetailsZ>({
        owner: labjack.device.resourceID(dev.key),
        variant: "warning",
        message: "Device connected",
        details: { rack: rack.key, device: dev.key, connected: true },
      }),
    );
    await waitFor(async () =>
      expect((await findDialogTrigger()).textContent).toContain("Connected"),
    );
    expect((await findDialogTrigger()).textContent).not.toContain("Disconnected");
  });
});
