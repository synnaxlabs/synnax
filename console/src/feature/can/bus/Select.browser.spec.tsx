// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { can, status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { findDialogTrigger, pickOption } from "@/testutil";

const client = createTestClient();

describe("CAN.Bus.Select", async () => {
  const rack = await createBusRack(client);

  it("should display the selected bus in the trigger", async () => {
    const bus = await createBus(client, rack.key);
    await renderWithDeviceForm(<CAN.Bus.Select />, { deviceKey: bus.key, client });
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(bus.name));
  });

  it("should list each bus with its interface and select the picked one", async () => {
    const bus = await createBus(client, rack.key);
    await renderWithDeviceForm(<CAN.Bus.Select />, { deviceKey: "", client });
    fireEvent.click(await findDialogTrigger());
    // Every spec file shares the Core, so the list may hold more buses than it shows.
    fireEvent.change(await screen.findByPlaceholderText("Search devices..."), {
      target: { value: bus.name },
    });
    await waitFor(() => expect(screen.getAllByText("can0").length).toBeGreaterThan(0));
    await pickOption(bus.name, "Search devices...");
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(bus.name));
  });

  it.each([
    {
      kind: "a Kvaser adapter",
      adapter: {
        backend: "kvaser",
        ean: "73-30130-00965-3",
        serial: 10042,
        interface: 1,
      },
      name: "Kvaser · SN 10042 · CH 2",
    },
    {
      kind: "a virtual Kvaser adapter, which has no serial",
      adapter: {
        backend: "kvaser",
        ean: "00-00000-00000-0",
        serial: 0,
        interface: 0,
      },
      name: "Kvaser · CH 1",
    },
    {
      kind: "a gs_usb adapter",
      adapter: { backend: "gs_usb", serial: "0042002F3033510D35323839", interface: 1 },
      name: "gs_usb · SN 0042002F3033510D35323839 · CH 2",
    },
  ] as const)("should name the interface of $kind", async ({ adapter, name }) => {
    const bus = await createBus(client, rack.key, { adapter });
    await renderWithDeviceForm(<CAN.Bus.Select />, { deviceKey: "", client });
    fireEvent.click(await findDialogTrigger());
    // Every spec file shares the Core, so the list may hold more buses than it shows.
    fireEvent.change(await screen.findByPlaceholderText("Search devices..."), {
      target: { value: bus.name },
    });
    expect(await screen.findByText(name)).toBeTruthy();
  });

  it("should badge the selected bus with its status", async () => {
    const bus = await createBus(client, rack.key);
    await renderWithDeviceForm(<CAN.Bus.Select />, { deviceKey: bus.key, client });
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain("Disconnected"));
    await client.statuses.set(
      status.create<typeof can.bus.statusDetailsZ>({
        owner: can.bus.resourceID(bus.key),
        variant: "warning",
        message: "Error passive",
        details: can.bus.statusDetailsZ.parse({
          rack: rack.key,
          bus: bus.key,
          connected: true,
          state: "error_passive",
        }),
      }),
    );
    await waitFor(() => expect(trigger.textContent).toContain("Connected"));
    expect(trigger.textContent).not.toContain("Disconnected");
  });

  it("should open the connect modal from the footer", async () => {
    await renderWithDeviceForm(
      <>
        <CAN.Bus.Select />
        <Modals.Stack />
      </>,
      { deviceKey: "", client },
    );
    fireEvent.click(await findDialogTrigger());
    fireEvent.click(await screen.findByText("Connect CAN bus"));
    expect(await screen.findByPlaceholderText("Bus name")).toBeTruthy();
  });
});
