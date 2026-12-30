// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Core } from "@/session/core";
import type { Runtime } from "@/session/runtime";

const invoke = vi.hoisted(() => vi.fn());

vi.mock("@tauri-apps/api/core", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  invoke,
}));

describe("a proxy that fails after the first render", () => {
  const TRUST = { cnsa2: true };
  let fail: (error: Runtime.TLSProxyError) => void;

  // A new module knows no error yet, as in a page that just opened.
  const load = async (): Promise<typeof Core> => {
    vi.resetModules();
    return (await import("@/session/core")).Core;
  };

  beforeEach(() => {
    vi.stubGlobal("__SYNNAX_TLS_PROXY__", "http://127.0.0.1:9/secret");
    const { promise, resolve } = Promise.withResolvers<Runtime.TLSProxyError>();
    fail = resolve;
    invoke.mockReturnValue(promise);
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    invoke.mockReset();
  });

  it("should give the status", async () => {
    const { useProxyStatus } = await load();
    const { result } = renderHook(() => useProxyStatus(TRUST));
    expect(result.current).toBeUndefined();
    fail({ kind: "other", error: "no module" });
    await waitFor(() =>
      expect(result.current).toMatchObject({
        variant: "error",
        message: "CNSA 2.0 proxy not running",
        description: expect.stringContaining("no module"),
      }),
    );
  });

  it("should give the reason", async () => {
    const { useProxyReason } = await load();
    const { result } = renderHook(() => useProxyReason(TRUST));
    expect(result.current).toBeUndefined();
    fail({ kind: "other", error: "no module" });
    await waitFor(() =>
      expect(result.current).toContainEqual({
        text: "It failed with this error: no module.",
      }),
    );
  });
});
