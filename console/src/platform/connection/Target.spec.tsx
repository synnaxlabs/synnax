// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { label } from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
} from "@synnaxlabs/client/testutil";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { Connection } from "@/platform/connection";
import { createCore, createCoreState } from "@/session/core/testutil";
import { createStatusConsoleWrapper, UNLICENSED_STATUS } from "@/testutil";

describe("Connection.Target", () => {
  it("should label a Core that answers without a license as unlicensed", async () => {
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: UNLICENSED_STATUS,
    });
    render(<Connection.Target />, { wrapper });
    expect(await screen.findAllByText("Unlicensed")).not.toHaveLength(0);
    expect(screen.queryByText("Unreachable")).toBeNull();
  });

  it("should put the host of an IPv6 Core in brackets", async () => {
    const core = createCore("Local", { host: "::1" });
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: UNLICENSED_STATUS,
      preloadedState: createCoreState([core], core.key),
    });
    render(<Connection.Target />, { wrapper });
    expect(await screen.findByText(`[::1]:${core.port}`)).toBeTruthy();
  });

  it("should label a Core that denies the stream of changes", async () => {
    const root = createTestClient();
    const denied = await createTestClientWithPolicy(root, {
      name: "test",
      objects: [label.resourceID("")],
      actions: ["retrieve"],
    });
    // The Core can deny the stream before the first check answers.
    await expect.poll(() => denied.connection.status.variant).toBe("warning");
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: denied.connection.status,
    });
    render(<Connection.Target />, { wrapper });
    expect(await screen.findAllByText("No live updates")).not.toHaveLength(0);
    expect(screen.queryByText("Reconnecting")).toBeNull();
    await denied.close();
    await root.close();
  });
});
