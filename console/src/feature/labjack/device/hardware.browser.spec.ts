// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import { describe, it } from "vitest";

import { LabJack } from "@/feature/labjack";
import { Device } from "@/platform/device";
import { renderModalOpener } from "@/platform/modals/testutil";

const client = createTestClient();

describe("LabJack.Device.HARDWARE.Configure", () => {
  it("should show the connection of the device", async () => {
    const rack = await client.racks.create({ name: uniqueName("labjack_rack") });
    const dev = await client.labjack.devices.create({
      rack: rack.key,
      name: uniqueName("labjack_dev"),
      serial: Math.floor(Math.random() * 400_000) * 10_000 + 5,
      connection: "LJM_ctETHERNET",
      model: "t7",
      ports: { model: "t7" },
    });
    await renderModalOpener(
      Device.useConfigureModal,
      [{ deviceKey: dev.key, hardware: LabJack.Device.HARDWARE }],
      { client },
    );
    await screen.findByText("LJM_ctETHERNET");
  });
});
