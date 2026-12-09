// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { CAN } from "@/feature/can";
import { createBus, createBusRack } from "@/feature/can/testutil";
import { renderLinkedModal } from "@/testutil";

const client = createTestClient();

describe("CAN.Bus.useLink", () => {
  it("should open the connect form of the linked bus", async () => {
    const rack = await createBusRack(client);
    const bus = await createBus(client, rack.key);
    await renderLinkedModal(CAN.Bus.useLink, client, bus.key);
    expect(await screen.findByDisplayValue("can0")).toBeTruthy();
  });
});
