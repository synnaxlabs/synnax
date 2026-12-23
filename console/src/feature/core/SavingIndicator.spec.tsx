// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { act, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished } from "vitest";

import { Core } from "@/feature/core";
import { createConsoleWrapper } from "@/testutil";

const client = createTestClient();

const DISK_FULL_STATUS_KEY = "storage_fault/disk_full";

describe("feature/core/SavingIndicator", () => {
  it("should show only while the status of a full disk exists", async () => {
    await client.statuses.delete([DISK_FULL_STATUS_KEY]);
    onTestFinished(async () => {
      await client.statuses.delete([DISK_FULL_STATUS_KEY]);
    });
    const { wrapper } = await createConsoleWrapper({ client });
    await act(async () => {
      render(<Core.SavingIndicator />, { wrapper });
    });
    expect(screen.queryByText("Not saving")).toBeNull();
    await client.statuses.set(
      status.create({
        key: DISK_FULL_STATUS_KEY,
        variant: "error",
        message: "Data is not being saved",
        description: "The disk is full.",
      }),
    );
    expect(await screen.findByText("Not saving")).toBeTruthy();
    await client.statuses.delete([DISK_FULL_STATUS_KEY]);
    await waitFor(() => expect(screen.queryByText("Not saving")).toBeNull());
  });
});
