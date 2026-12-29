// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { describe, expect, it, onTestFinished, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "tauri" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Core } from "@/platform/core";
import { createCore, keychainAccount } from "@/session/core/testutil";

/** Answers a read of the keychain with the tokens, by account. */
const holdTokens = (tokens: Record<string, string>): void => {
  mockIPC((cmd, args) => {
    if (cmd !== "keychain_get") return undefined;
    const { account } = args as { account: string };
    return tokens[account] ?? null;
  });
  onTestFinished(clearMocks);
};

describe("Core.retrieveSavedParams", () => {
  it("should resume the saved session of a Core and keep it after the client", async () => {
    const core = createCore("Central", { host: "central.example.com", password: "" });
    holdTokens({ [keychainAccount(core)]: "saved" });
    expect(await Core.retrieveSavedParams(core)).toEqual({
      host: "central.example.com",
      port: core.port,
      insecure: core.insecure,
      token: "saved",
      sessionPersistent: true,
    });
  });

  it("should prefer the session that the Core holds now", async () => {
    const core = createCore("Central", { token: "newer" });
    holdTokens({ [keychainAccount(core)]: "saved" });
    expect((await Core.retrieveSavedParams(core))?.token).toBe("newer");
  });

  it("should give nothing for a Core with no saved session", async () => {
    holdTokens({});
    expect(await Core.retrieveSavedParams(createCore("Central"))).toBeUndefined();
  });

  it("should never read the session of another user of the same Core", async () => {
    const core = createCore("Central", { username: "operator" });
    holdTokens({ [keychainAccount({ ...core, username: "owner" })]: "saved" });
    expect(await Core.retrieveSavedParams(core)).toBeUndefined();
  });
});
