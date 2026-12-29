// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Rack } from "@/platform/rack";
import { renderWithStatus, UNREACHABLE_STATUS } from "@/testutil";

const client = createTestClient();

const CONNECTED: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "success",
  message: "Connected",
};

const Reason = ({ rack }: { rack: number }): ReactElement => {
  const reason = Rack.useBlockedReason({ integration: "opc", name: "OPC UA", rack });
  return <p>{reason?.message ?? "Not blocked"}</p>;
};

describe("useBlockedReason", () => {
  it("should not call a Driver stopped while the Core is out of reach", async () => {
    const rack = await client.racks.create({
      name: uniqueName("rack"),
      integrations: ["opc"],
    });
    const { setStatus } = await renderWithStatus(<Reason rack={rack.key} />, {
      client,
      status: CONNECTED,
    });
    expect(await screen.findByText("Driver not running")).toBeTruthy();
    setStatus(UNREACHABLE_STATUS);
    expect(await screen.findByText("Driver status unknown")).toBeTruthy();
    setStatus(CONNECTED);
    expect(await screen.findByText("Driver not running")).toBeTruthy();
  });
});
