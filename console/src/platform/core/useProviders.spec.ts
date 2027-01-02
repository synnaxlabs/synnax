// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { auth } from "@synnaxlabs/client";
import { act, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri"; tlsProxy?: string } => ({
  engine: "tauri",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Core } from "@/platform/core";
import { answerMethods } from "@/platform/core/testutil";
import { fetchURLsOf, renderHookWithConsole, TLS_PROXY } from "@/testutil";

// a dead port: only the stubbed methods request is answered
const CORE = { host: "127.0.0.1", port: 9098, insecure: false };

const PROVIDER: auth.OIDCLogin = {
  provider: "company-sso",
  issuer: "https://sso.example.com",
  authorizationEndpoint: "https://sso.example.com/authorize",
  clientId: "synnax",
};

describe("useProviders", () => {
  beforeEach(() => {
    mocks.tlsProxy = TLS_PROXY;
  });

  it("should read the providers of a CNSA 2.0 Core through the TLS proxy", async () => {
    const answered = answerMethods(["oidc"]);
    const { result } = await renderHookWithConsole(() =>
      Core.useProviders({ ...CORE, cnsa2: true }, true),
    );
    await waitFor(() => expect(result.current.providers).toEqual([]));
    expect(fetchURLsOf(answered)).toEqual([
      `${TLS_PROXY}/cnsa2/127.0.0.1/9098/api/v1/auth/methods`,
    ]);
  });

  it("should read the providers through the TLS proxy that the caller passes", async () => {
    mocks.tlsProxy = undefined;
    const answered = answerMethods(["oidc"]);
    const { result } = await renderHookWithConsole(() =>
      Core.useProviders({ ...CORE, tlsProxy: TLS_PROXY }, true),
    );
    await waitFor(() => expect(result.current.providers).toEqual([]));
    expect(fetchURLsOf(answered)).toEqual([
      `${TLS_PROXY}/127.0.0.1/9098/api/v1/auth/methods`,
    ]);
  });

  it("should read the providers of another Core directly", async () => {
    const answered = answerMethods(["oidc"]);
    const { result } = await renderHookWithConsole(() =>
      Core.useProviders({ ...CORE, cnsa2: false }, true),
    );
    await waitFor(() => expect(result.current.providers).toEqual([]));
    expect(fetchURLsOf(answered)).toEqual([
      "https://127.0.0.1:9098/api/v1/auth/methods",
    ]);
  });

  it("should keep a failed read's error until a retry reads the providers", async () => {
    const { result } = await renderHookWithConsole(() =>
      Core.useProviders({ ...CORE, cnsa2: false }, true),
    );
    await waitFor(() => expect(result.current.error).toBeInstanceOf(Error));
    expect(result.current.providers).toBeUndefined();
    expect(result.current.pending).toBe(false);
    answerMethods(["oidc"], [PROVIDER]);
    act(() => result.current.retry());
    expect(result.current.pending).toBe(true);
    expect(result.current.error).toBeInstanceOf(Error);
    await waitFor(() => expect(result.current.providers).toEqual([PROVIDER]));
    expect(result.current.error).toBeUndefined();
    expect(result.current.pending).toBe(false);
  });
});
