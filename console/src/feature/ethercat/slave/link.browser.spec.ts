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
import { describe, expect, it } from "vitest";

import { EtherCAT } from "@/feature/ethercat";
import { createMaster, createSlave } from "@/feature/ethercat/testutil";
import { renderLinkedModal } from "@/testutil";

const client = createTestClient();

describe("EtherCAT.Slave.useLink", () => {
  it("should open the typed configure form for the linked slave", async () => {
    const rack = await client.racks.create({ name: uniqueName("ethercat_rack") });
    const slave = await createSlave(client, await createMaster(client, rack.key));
    await renderLinkedModal(EtherCAT.Slave.useLink, client, slave.key);
    expect(await screen.findByDisplayValue(slave.name)).toBeTruthy();
  });
});
