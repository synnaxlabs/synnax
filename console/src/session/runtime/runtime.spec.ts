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

import type { Runtime } from "@/session/runtime";

const tauri = vi.hoisted(() => ({ value: false, invoke: vi.fn() }));

vi.mock("@tauri-apps/api/core", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  isTauri: () => tauri.value,
  invoke: tauri.invoke,
}));

const load = async (): Promise<typeof Runtime> => {
  vi.resetModules();
  return (await import("@/session/runtime")).Runtime;
};

describe("Runtime.PROGRAM_NAME", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each([
    [false, "Synnax Console"],
    [true, "Synnax Desktop"],
  ])("should follow the program, with DESKTOP %s", async (desktop, name) => {
    vi.stubGlobal("DESKTOP", desktop);
    expect((await load()).PROGRAM_NAME).toBe(name);
  });
});

describe("Runtime.CORE_SELECTABLE", () => {
  afterEach(() => {
    tauri.value = false;
    vi.unstubAllGlobals();
  });

  it("should be false for a web build that a Core serves", async () => {
    vi.stubGlobal("IS_DEV", false);
    expect((await load()).CORE_SELECTABLE).toBe(false);
  });

  it("should be true on the dev server", async () => {
    vi.stubGlobal("IS_DEV", true);
    expect((await load()).CORE_SELECTABLE).toBe(true);
  });

  it("should be true on desktop", async () => {
    vi.stubGlobal("IS_DEV", false);
    tauri.value = true;
    expect((await load()).CORE_SELECTABLE).toBe(true);
  });
});

describe("Runtime.getTLSProxyError", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("should be undefined when the shell sets no error", async () => {
    expect((await load()).getTLSProxyError()).toBeUndefined();
  });

  it("should read the error that the shell sets", async () => {
    const error = { kind: "no_certificate", path: "/ca.pem", variable: "VAR" };
    vi.stubGlobal("__SYNNAX_TLS_PROXY_ERROR__", error);
    expect((await load()).getTLSProxyError()).toEqual(error);
  });

  it("should read an error of an unknown shape as another error", async () => {
    vi.stubGlobal("__SYNNAX_TLS_PROXY_ERROR__", "bind failed");
    expect((await load()).getTLSProxyError()).toEqual({
      kind: "other",
      error: "bind failed",
    });
  });
});

describe("Runtime.useTLSProxyError", () => {
  beforeEach(() => {
    vi.stubGlobal("__SYNNAX_TLS_PROXY__", "http://127.0.0.1:9/secret");
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    tauri.invoke.mockReset();
  });

  it("should render the error of a proxy whose TLS fails after the start", async () => {
    let fail = (_: unknown): void => {};
    tauri.invoke.mockReturnValue(new Promise((resolve) => (fail = resolve)));
    const runtime = await load();
    const first = renderHook(runtime.useTLSProxyError);
    const second = renderHook(runtime.useTLSProxyError);
    expect(first.result.current).toBeUndefined();
    const error = { kind: "other", error: "no module" };
    fail(error);
    await waitFor(() => expect(first.result.current).toEqual(error));
    expect(second.result.current).toEqual(error);
    expect(runtime.getTLSProxyError()).toEqual(error);
    expect(tauri.invoke.mock.calls).toEqual([["tls_proxy_failure"]]);
  });

  it("should stay undefined when the TLS of the proxy works", async () => {
    tauri.invoke.mockResolvedValue(null);
    const runtime = await load();
    const { result } = renderHook(runtime.useTLSProxyError);
    await waitFor(() => expect(tauri.invoke).toHaveBeenCalledOnce());
    expect(result.current).toBeUndefined();
  });

  it("should not ask when no proxy runs", async () => {
    vi.stubGlobal("__SYNNAX_TLS_PROXY__", undefined);
    const runtime = await load();
    renderHook(runtime.useTLSProxyError);
    expect(tauri.invoke).not.toHaveBeenCalled();
  });
});
