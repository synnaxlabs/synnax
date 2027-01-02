// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri"; tlsProxy?: string } => ({
  engine: "tauri",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Core } from "@/platform/core";
import { answerMethods } from "@/platform/core/testutil";
import { fetchURLsOf, TLS_PROXY } from "@/testutil";

// a dead port: only the stubbed methods request is answered
const CORE = { host: "127.0.0.1", port: 9098 };

describe("useAcceptedMethods", () => {
  it("should accept passwords before a Core answers", () => {
    const { result } = renderHook(() => Core.useAcceptedMethods());
    expect(result.current).toEqual({
      password: true,
      oidc: false,
      apiKey: true,
      pending: true,
    });
  });

  it("should report the methods of the Core", async () => {
    answerMethods(["oidc", "api_key"]);
    const { result } = renderHook(() => Core.useAcceptedMethods(CORE));
    await waitFor(() =>
      expect(result.current).toEqual({
        password: false,
        oidc: true,
        apiKey: true,
        pending: false,
      }),
    );
  });

  it("should keep passwords when the methods cannot be read", async () => {
    const answered = answerMethods(["oidc"]);
    const { result, rerender } = renderHook(
      ({ port }) => Core.useAcceptedMethods({ host: CORE.host, port }),
      { initialProps: { port: CORE.port } },
    );
    await waitFor(() => expect(result.current.password).toBe(false));
    answered.mockRestore();
    rerender({ port: 9099 });
    await waitFor(() => expect(result.current.password).toBe(true));
  });

  it("should read the methods of a CNSA 2.0 Core through the TLS proxy", async () => {
    mocks.tlsProxy = TLS_PROXY;
    onTestFinished(() => {
      mocks.tlsProxy = undefined;
    });
    const answered = answerMethods(["oidc"]);
    const { result } = renderHook(() =>
      Core.useAcceptedMethods({ ...CORE, insecure: false, cnsa2: true }),
    );
    await waitFor(() => expect(result.current.oidc).toBe(true));
    expect(fetchURLsOf(answered)).toEqual([
      `${TLS_PROXY}/cnsa2/127.0.0.1/9098/api/v1/auth/methods`,
    ]);
  });

  it("should read the methods through the TLS proxy that the caller passes", async () => {
    const answered = answerMethods(["oidc"]);
    const { result } = renderHook(() =>
      Core.useAcceptedMethods({ ...CORE, insecure: false, tlsProxy: TLS_PROXY }),
    );
    await waitFor(() => expect(result.current.oidc).toBe(true));
    expect(fetchURLsOf(answered)).toEqual([
      `${TLS_PROXY}/127.0.0.1/9098/api/v1/auth/methods`,
    ]);
  });
});
