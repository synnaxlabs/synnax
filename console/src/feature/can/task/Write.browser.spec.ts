// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { CAN } from "@/feature/can";
import { createCANDevice } from "@/feature/can/testutil";
import { createTestDevice } from "@/platform/device/testutil";
import { createTarget } from "@/platform/icd/testutil";
import {
  awaitEditableForm,
  preloadForms,
  renderTaskFormTab,
  selectFromDropdown,
} from "@/platform/task/testutil";

await preloadForms(CAN.Task.FORMS);

const client = createTestClient();

const VALVE = icd.binaryPayloadZ.parse({
  format: "binary",
  identifier: icd.canIdentifierZ.parse({ type: "can", id: 0x123 }),
  fields: [
    icd.binaryFieldZ.parse({
      name: "valve",
      kind: "unsigned",
      startBit: 0,
      bitLength: 8,
    }),
  ],
});

describe("CAN write task form", () => {
  it("should keep the device and show why the Core refuses a listen-only one", async () => {
    const dev = await createCANDevice(client);
    const listening = await createTestDevice(
      client,
      {
        name: uniqueName("can"),
        make: CAN.Device.MAKE,
        model: CAN.Device.MAKE,
        rack: dev.rack,
        properties: { ...CAN.Device.ZERO_PROPERTIES, port: "can1", listenOnly: true },
      },
      CAN.Device.SCHEMAS,
    );
    const draft = await client.tasks.create(
      {
        name: "write task",
        type: CAN.Task.WRITE_TYPE,
        config: CAN.Task.WRITE_SCHEMAS.config.parse({
          device: dev.key,
          targets: [await createTarget(client, VALVE)],
        }),
      },
      CAN.Task.WRITE_SCHEMAS,
    );
    const onStatuses = vi.fn();
    await renderTaskFormTab(CAN.Task.FORMS[CAN.Task.WRITE_TYPE], {
      client,
      taskKey: draft.key,
      onStatuses,
    });
    await awaitEditableForm();
    await selectFromDropdown(dev.name, listening.name, "Search devices...");
    await waitFor(() =>
      expect(onStatuses.mock.calls.flat(2)).toContainEqual(
        expect.objectContaining({
          message: "Failed to save change",
          description: expect.stringContaining(
            `device ${listening.name} is listen-only, so a write task cannot send on it`,
          ),
        }),
      ),
    );
    const { config } = await client.tasks.retrieve({
      key: draft.key,
      schemas: CAN.Task.WRITE_SCHEMAS,
    });
    expect(config.device).toBe(dev.key);
  });
});
