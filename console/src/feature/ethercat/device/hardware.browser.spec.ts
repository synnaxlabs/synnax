// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ethercat } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createBusSlave, createMaster } from "@/feature/ethercat/testutil";
import { Device } from "@/platform/device";
import { createRunningRack } from "@/platform/device/testutil";
import { renderModalOpener } from "@/platform/modals/testutil";

const client = createTestClient();

describe("EtherCAT.Device.HARDWARE", () => {
  it("should find the slaves of the rack with the network name and slot", async () => {
    const { HARDWARE } = EtherCAT.Device;
    const rack = await createRunningRack(client, HARDWARE.key);
    const master = await createMaster(client, rack.key);
    const networkName = id.create();
    await client.ethercat.masters.dispatch(
      master.key,
      ethercat.master.set({ path: ["network_name"], value: networkName }),
    );
    await createBusSlave(client, master);
    const second = await createBusSlave(client, master, { identifier: "" });
    await renderModalOpener(Device.useFindModal, [{ hardware: HARDWARE }], { client });
    await screen.findByText(second.name);
    expect(screen.getByText(`${networkName}, slot 2`)).toBeTruthy();
  });
});
