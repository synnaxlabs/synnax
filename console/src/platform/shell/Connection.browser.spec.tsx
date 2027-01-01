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
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import type { Runtime } from "@/session/runtime";

const mocks = vi.hoisted(
  (): {
    engine: "web" | "tauri";
    tlsProxy?: string;
    tlsProxyError?: Runtime.TLSProxyError;
  } => ({
    engine: "tauri",
  }),
);

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Shell } from "@/platform/shell";
import { CONNECTION_PARAMS } from "@/session/core/testutil";
import {
  captureFetchURLs,
  createConnectedConsoleWrapper,
  createStatusConsoleWrapper,
  TLS_PROXY,
  TLS_PROXY_ERROR,
  UNLICENSED_STATUS,
} from "@/testutil";

const CORE = { name: "Local", ...CONNECTION_PARAMS };

describe("Connection", () => {
  it("should report the live client status for the connected Core", async () => {
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
    });
    render(<Shell.Connection core={CORE} />, { wrapper });
    expect(await screen.findByRole("button", { name: "Connected" })).toBeTruthy();
  });

  it("should name the Core, with an IPv6 host in brackets, on hover", async () => {
    const { wrapper } = await createStatusConsoleWrapper({
      client: null,
      status: UNLICENSED_STATUS,
    });
    render(<Shell.Connection core={{ ...CORE, host: "::1" }} />, { wrapper });
    fireEvent.pointerOver(await screen.findByRole("button"), { pointerType: "mouse" });
    const tooltip = await screen.findByRole("tooltip");
    expect(within(tooltip).getByText(CORE.name)).toBeTruthy();
    expect(within(tooltip).getByText(`[::1]:${CORE.port}`)).toBeTruthy();
  });

  it("should check a Core that shares the host and port but not the TLS mode", async () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    onTestFinished(() => warn.mockRestore());
    mockIPC((cmd) => {
      if (cmd === "core_certificate") throw new Error("connection refused");
    });
    onTestFinished(clearMocks);
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
    });
    render(<Shell.Connection core={{ ...CORE, insecure: false }} />, { wrapper });
    await waitFor(() =>
      expect(warn).toHaveBeenCalledWith(
        "Failed to read the certificate of the Core",
        expect.any(Error),
      ),
    );
    expect(await screen.findByRole("button", { name: "Unreachable" })).toBeTruthy();
  });

  it("should check a CNSA 2.0 Core through the TLS proxy", async () => {
    mocks.tlsProxy = TLS_PROXY;
    onTestFinished(() => {
      mocks.tlsProxy = undefined;
    });
    const urls = captureFetchURLs();
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
    });
    const core = { ...CORE, insecure: false, cnsa2: true };
    render(<Shell.Connection core={core} />, { wrapper });
    expect(await screen.findByRole("button", { name: "Unreachable" })).toBeTruthy();
    const { host, port } = CONNECTION_PARAMS;
    expect(urls()).toContain(
      `${TLS_PROXY}/cnsa2/${host}/${port}/api/v1/connectivity/check`,
    );
  });

  it("should report a CNSA 2.0 Core unreachable when the proxy did not start", async () => {
    mocks.tlsProxyError = TLS_PROXY_ERROR;
    onTestFinished(() => {
      mocks.tlsProxyError = undefined;
    });
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: CONNECTION_PARAMS,
    });
    // The connected client checks its own Core over plain HTTP; a check of this Core
    // would use TLS.
    const urls = captureFetchURLs();
    const core = { ...CORE, insecure: false, cnsa2: true };
    render(<Shell.Connection core={core} />, { wrapper });
    expect(await screen.findByRole("button", { name: "Unreachable" })).toBeTruthy();
    expect(urls().filter((url) => url.startsWith("https://"))).toEqual([]);
  });

  it("should stay nominal when the Core rejects the credentials", async () => {
    const { wrapper } = await createConnectedConsoleWrapper({
      client: null,
      connParams: { ...CONNECTION_PARAMS, password: "not-seldon" },
    });
    render(<Shell.Connection core={CORE} />, { wrapper });
    expect(await screen.findByRole("button", { name: "Connected" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Unreachable" })).toBeNull();
  });

  it("should stay nominal when the Core refuses requests for want of a license", async () => {
    const { wrapper } = await createStatusConsoleWrapper({
      client: createTestClient(),
      status: UNLICENSED_STATUS,
    });
    render(<Shell.Connection core={CORE} />, { wrapper });
    expect(await screen.findByRole("button", { name: "Connected" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Unreachable" })).toBeNull();
  });

  it("should stay nominal when the Core reports an incompatible version", async () => {
    const { wrapper } = await createStatusConsoleWrapper({
      client: createTestClient(),
      status: {
        ...connection.DEFAULT_STATUS,
        variant: "error",
        message: "Core version not supported",
        details: {
          ...connection.DEFAULT_STATUS.details,
          reason: "incompatible",
          clientVersion: "0.61.0",
          nodeVersion: "0.60.1",
          clientServerCompatible: false,
        },
      },
    });
    render(<Shell.Connection core={CORE} />, { wrapper });
    expect(await screen.findByRole("button", { name: "Connected" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Unreachable" })).toBeNull();
  });
});
