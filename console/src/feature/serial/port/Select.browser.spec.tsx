// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Serial } from "@/feature/serial";
import { createPort, createPortRack } from "@/feature/serial/testutil";
import { renderWithDeviceForm } from "@/platform/device/testutil";
import { Modals } from "@/platform/modals";
import { findDialogTrigger, pickOption } from "@/testutil";

const client = createTestClient();

describe("Serial.Port.Select", async () => {
  const rack = await createPortRack(client);

  it("should display the selected port in the trigger", async () => {
    const port = await createPort(client, rack.key);
    await renderWithDeviceForm(<Serial.Port.Select />, { deviceKey: port.key, client });
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(port.name));
  });

  it("should list each port with its path and select the picked one", async () => {
    const port = await createPort(client, rack.key);
    await renderWithDeviceForm(<Serial.Port.Select />, { deviceKey: "", client });
    fireEvent.click(await findDialogTrigger());
    // Every spec file shares the Core, so the list may hold more ports than it shows.
    fireEvent.change(await screen.findByPlaceholderText("Search devices..."), {
      target: { value: port.name },
    });
    await waitFor(() =>
      expect(screen.getAllByText("/dev/ttyUSB0").length).toBeGreaterThan(0),
    );
    await pickOption(port.name, "Search devices...");
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(port.name));
  });

  it("should open the connect modal from the footer", async () => {
    await renderWithDeviceForm(
      <>
        <Serial.Port.Select />
        <Modals.Stack />
      </>,
      { deviceKey: "", client },
    );
    fireEvent.click(await findDialogTrigger());
    fireEvent.click(await screen.findByText("Connect Serial device"));
    expect(await screen.findByPlaceholderText("Device name")).toBeTruthy();
  });
});
