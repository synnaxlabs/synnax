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

import { HTTP } from "@/feature/http";
import { renderLinkedModal } from "@/testutil";

const client = createTestClient();

describe("HTTP.Server.useLink", () => {
  it("should open the connect form of the linked server", async () => {
    const rack = await client.racks.create({ name: uniqueName("http_rack") });
    const server = await client.http.servers.create({
      rack: rack.key,
      name: uniqueName("http_server"),
      address: { host: "plc.local" },
    });
    await renderLinkedModal(HTTP.Server.useLink, client, server.key);
    expect(await screen.findByDisplayValue("plc.local")).toBeTruthy();
  });
});
