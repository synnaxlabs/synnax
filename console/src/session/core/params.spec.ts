// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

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

import { Core } from "@/session/core";
import { TLS_PROXY_DESCRIPTION, TLS_PROXY_ERROR } from "@/testutil";

const PROXY = "http://127.0.0.1:5000/secret";
const CA = "a1".repeat(32);
const ADDRESS = { host: "core.lan", port: 9090, insecure: false };

describe("reachParamsOf", () => {
  afterEach(() => {
    mocks.tlsProxy = undefined;
  });

  it("should reach a Core without CNSA 2.0 directly", () => {
    mocks.tlsProxy = PROXY;
    expect(Core.reachParamsOf({ ...ADDRESS, cnsa2: false })).toEqual(ADDRESS);
    expect(Core.reachParamsOf(ADDRESS)).toEqual(ADDRESS);
  });

  it("should reach a CNSA 2.0 Core through the proxy", () => {
    mocks.tlsProxy = PROXY;
    expect(Core.reachParamsOf({ ...ADDRESS, cnsa2: true })).toEqual({
      ...ADDRESS,
      tlsProxy: `${PROXY}/cnsa2`,
    });
  });

  it("should reach a CNSA 2.0 Core directly when no proxy runs", () => {
    expect(Core.reachParamsOf({ ...ADDRESS, cnsa2: true })).toEqual(ADDRESS);
  });

  it("should name the accepted CA of a Core to the proxy", () => {
    mocks.tlsProxy = PROXY;
    expect(Core.reachParamsOf({ ...ADDRESS, ca: CA })).toEqual({
      ...ADDRESS,
      tlsProxy: `${PROXY}/ca=${CA}`,
    });
  });

  it("should let the CA file of the proxy decide for a CNSA 2.0 Core", () => {
    mocks.tlsProxy = PROXY;
    expect(Core.reachParamsOf({ ...ADDRESS, cnsa2: true, ca: CA })).toEqual({
      ...ADDRESS,
      tlsProxy: `${PROXY}/cnsa2`,
    });
  });
});

describe("proxyStatusOf", () => {
  afterEach(() => {
    mocks.tlsProxyError = undefined;
  });

  it("should give why the proxy did not start for a CNSA 2.0 Core", () => {
    mocks.tlsProxyError = TLS_PROXY_ERROR;
    expect(Core.proxyStatusOf({ cnsa2: true })).toMatchObject({
      variant: "error",
      message: "CNSA 2.0 proxy not running",
      description: TLS_PROXY_DESCRIPTION,
      details: { reason: "unreachable" },
    });
  });

  it("should give why the proxy did not start for a Core with an accepted CA", () => {
    mocks.tlsProxyError = { kind: "other", error: "address in use" };
    expect(Core.proxyStatusOf({ ca: CA })).toMatchObject({
      variant: "error",
      message: "TLS proxy not running",
      description:
        "The Console's TLS proxy did not start. It failed with this error: address " +
        "in use. Restart the Console after you fix it.",
    });
  });

  it("should give no status for a Core that needs no proxy", () => {
    mocks.tlsProxyError = TLS_PROXY_ERROR;
    expect(Core.proxyStatusOf({ cnsa2: false })).toBeUndefined();
    expect(Core.proxyStatusOf()).toBeUndefined();
  });

  it("should give no status when the proxy did not fail", () => {
    expect(Core.proxyStatusOf({ cnsa2: true })).toBeUndefined();
  });
});

describe("useProxyReason", () => {
  afterEach(() => {
    mocks.tlsProxyError = undefined;
  });

  const reason = () =>
    renderHook(() => Core.useProxyReason({ cnsa2: true })).result.current;
  const FILE = { path: "/etc/ca.pem", variable: "SYNNAX_CLIENT_CA_CERT" };
  const START = { text: "The Console's CNSA 2.0 proxy did not start. " };
  const END = { text: " Restart the Console after you fix it." };
  const FILE_PARTS = [
    { text: FILE.path, code: true },
    { text: ", which " },
    { text: FILE.variable, code: true },
  ];

  it("should name a missing CA file", () => {
    mocks.tlsProxyError = { kind: "missing", ...FILE, error: "not found" };
    expect(reason()).toEqual([
      START,
      { text: "The CA file " },
      ...FILE_PARTS,
      { text: " names," },
      { text: " does not exist." },
      END,
    ]);
  });

  it("should give the cause of a CA file the Console cannot read", () => {
    mocks.tlsProxyError = { kind: "unreadable", ...FILE, error: "bad base64." };
    expect(reason()).toEqual([
      START,
      { text: "The Console cannot read the CA file " },
      ...FILE_PARTS,
      { text: " names: bad base64." },
      END,
    ]);
  });

  describe("a file that the Console cannot use", () => {
    const path = "C:\\data\\fips.dll";

    it.each(["Access is denied.", "Access is denied"])(
      "should name the step and the path for the error %s",
      (error) => {
        mocks.tlsProxyError = { kind: "file", step: "write to", path, error };
        expect(reason()).toEqual([
          START,
          { text: "The Console cannot write to " },
          { text: path, code: true },
          { text: " because of this error: Access is denied." },
          END,
        ]);
      },
    );

    it("should mark the path as code in the status", () => {
      mocks.tlsProxyError = {
        kind: "file",
        step: "write to",
        path,
        error: "Access is denied.",
      };
      expect(Core.proxyStatusOf({ cnsa2: true })?.description).toEqual(
        "The Console's CNSA 2.0 proxy did not start. The Console cannot write to " +
          `\`${path}\` because of this error: Access is denied. Restart the Console ` +
          "after you fix it.",
      );
    });
  });

  it("should give the error of another failure", () => {
    mocks.tlsProxyError = { kind: "other", error: "address in use" };
    expect(Core.proxyStatusOf({ cnsa2: true })?.description).toEqual(
      "The Console's CNSA 2.0 proxy did not start. It failed with this error: " +
        "address in use. Restart the Console after you fix it.",
    );
  });
});
