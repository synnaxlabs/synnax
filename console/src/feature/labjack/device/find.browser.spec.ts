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
import { fireEvent, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { LabJack } from "@/feature/labjack";
import { Device } from "@/platform/device";
import { createRunningRack } from "@/platform/device/testutil";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";

const client = createTestClient();

const randomSerial = (): number => Math.floor(Math.random() * 400_000) * 10_000 + 7;

describe("LabJack.Device.TYPED_HARDWARE find view", () => {
  it("should list typed devices and configure the one the user picks", async () => {
    const rack = await createRunningRack(client, LabJack.Device.INTEGRATION_KEY);
    const create = async (identifier?: string) =>
      await client.labjack.devices.create({
        rack: rack.key,
        name: uniqueName("labjack_dev"),
        serial: randomSerial(),
        connection: "LJM_ctUSB",
        model: "t7",
        ports: { model: "t7" },
        identifier,
      });
    const dev = await create();
    const configured = await create("t7_9");
    const { result } = await renderModalOpener(
      Device.useFindModal,
      [{ hardware: LabJack.Device.TYPED_HARDWARE }],
      { client },
    );
    await screen.findByText(dev.name);
    expect(await screen.findByText(configured.name)).toBeTruthy();
    fireEvent.click(findButton("Configure"));
    fireEvent.change(await screen.findByRole("textbox", { name: /^Identifier/ }), {
      target: { value: "t7_2" },
    });
    fireEvent.click(findButton("Save"));
    expect(await result()).toBe(dev.key);
    const stored = await client.labjack.devices.retrieve({ key: dev.key });
    expect(stored.identifier).toBe("t7_2");
  });
});
