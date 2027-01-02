// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { connection, installation, MissingCredentialsError } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { treatment } from "@synnaxlabs/lyra/styletest";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "tauri" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Auth } from "@/feature/auth";
import { createCore, createCoreState } from "@/session/core/testutil";
import { createStatusConsoleWrapper } from "@/testutil";

const client = createTestClient();

const LOGGED_OUT: connection.Status = {
  ...connection.DEFAULT_STATUS,
  variant: "error",
  message: "Failed to authenticate",
  details: {
    ...connection.DEFAULT_STATUS.details,
    reason: "auth",
    error: new MissingCredentialsError("no credentials"),
  },
};

const CA = "a1".repeat(32);

// A dead port: only the read of the certificate gets an answer, from the command.
const CORE = createCore("alpha", {
  name: "Alpha",
  host: "core.lan",
  port: 9098,
  insecure: false,
  password: "",
});

// Unmount first, so that a late effect does not call the cleared mock.
afterEach(() => {
  cleanup();
  clearMocks();
});

describe("the certificate of a Core at login", () => {
  it("should show the code to compare in the text font", async () => {
    mockWindows("main");
    mockIPC((cmd) =>
      cmd === "core_certificate" ? { state: "unknown", ca: CA } : undefined,
    );
    const { wrapper } = await createStatusConsoleWrapper({
      client,
      status: LOGGED_OUT,
      preloadedState: createCoreState([CORE], CORE.key),
    });
    render(
      <Auth.ConnectionGuard>
        <span>workspace</span>
      </Auth.ConnectionGuard>,
      { wrapper },
    );
    const code = await screen.findByText(installation.certificateCode(CA));
    expect(treatment(code)).toBe("prose");
  });
});
