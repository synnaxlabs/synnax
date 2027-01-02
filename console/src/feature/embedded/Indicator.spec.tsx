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
  TEST_CREDENTIALS,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { Embedded } from "@/feature/embedded";
import {
  clearSupervisor,
  createDesktopWrapper,
  mockSupervisor,
} from "@/feature/embedded/testutil";
import { createStatusConsoleWrapper } from "@/testutil";

const { host, port } = testClientParams();
const { username, password } = TEST_CREDENTIALS;

describe("Embedded.Indicator", () => {
  afterEach(clearSupervisor);

  it("should show while the Core cannot be reached", async () => {
    // Nothing listens on the port, as in the gap while the Core restarts.
    mockSupervisor(() => ({
      state: "running",
      connection: { host: "127.0.0.1", port: 1, username, password },
    }));
    const { wrapper } = await createDesktopWrapper();
    render(<Embedded.Indicator />, { wrapper });
    expect(await screen.findByText("Reconnecting")).toBeTruthy();
  });

  it("should stay hidden while the Core is healthy", async () => {
    mockSupervisor(() => ({
      state: "running",
      connection: { host, port: Number(port), username, password },
    }));
    const { wrapper } = await createDesktopWrapper();
    render(
      <Embedded.Guard>
        <Embedded.Indicator />
        <span>workspace</span>
      </Embedded.Guard>,
      { wrapper },
    );
    // The guard shows the workspace only after the client connects.
    expect(await screen.findByText("workspace")).toBeTruthy();
    expect(screen.queryByText("Reconnecting")).toBeNull();
  });

  it("should stay hidden while the Core denies the stream of changes", async () => {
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
    render(<Embedded.Indicator />, { wrapper });
    expect(screen.queryByText("Reconnecting")).toBeNull();
    await denied.close();
    await root.close();
  });
});
