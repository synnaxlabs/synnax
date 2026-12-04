// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { UDP } from "@/feature/udp";
import { createTestDevice, renderWithDeviceForm } from "@/platform/device/testutil";
import { findDialogTrigger } from "@/testutil";

const client = createTestClient();

describe("UDP.Device.Select", () => {
  it("should show no connection state for the selected device", async () => {
    const dev = await createTestDevice(
      client,
      {
        make: UDP.Device.MAKE,
        model: UDP.Device.MAKE,
        properties: { localAddress: "127.0.0.1", localPort: 5032 },
      },
      UDP.Device.SCHEMAS,
    );
    await renderWithDeviceForm(<UDP.Device.Select />, { deviceKey: dev.key, client });
    const trigger = await findDialogTrigger();
    await waitFor(() => expect(trigger.textContent).toContain(dev.name));
    expect(screen.queryByText("Disconnected")).toBeNull();
    expect(screen.queryByText("Connected")).toBeNull();
  });
});
