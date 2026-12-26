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

import { Logix } from "@/feature/logix";
import { createController } from "@/feature/logix/testutil";
import { RackProbe, renderWithDeviceForm } from "@/platform/device/testutil";
import { findDialogTrigger, pickOption } from "@/testutil";

const client = createTestClient();

describe("Logix.Controller.Select", () => {
  it("should show the address of a controller and set its rack", async () => {
    const controller = await createController(client);
    await renderWithDeviceForm(
      <>
        <Logix.Controller.Select />
        <RackProbe />
      </>,
      { deviceKey: "", client },
    );
    fireEvent.click(await findDialogTrigger());
    // Other specs share the Core, so the first page of the list can leave it out.
    fireEvent.change(
      await screen.findByPlaceholderText("Search Allen-Bradley controllers..."),
      { target: { value: controller.name } },
    );
    const option = await screen.findByRole("option", {
      name: new RegExp(controller.name),
    });
    expect(option.textContent).toContain("127.0.0.1:44818");
    await pickOption(controller.name, "Search Allen-Bradley controllers...");
    await waitFor(() =>
      expect(screen.getByText(`rack:${controller.rack}`)).toBeTruthy(),
    );
    expect((await findDialogTrigger()).textContent).toContain(controller.name);
  });
});
