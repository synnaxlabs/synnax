// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri"; tlsProxy?: string } => ({
  engine: "tauri",
}));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Core } from "@/session/core";

const PROXY = "http://127.0.0.1:5000/secret";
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
      tlsProxy: PROXY,
    });
  });

  it("should reach a CNSA 2.0 Core directly when no proxy runs", () => {
    expect(Core.reachParamsOf({ ...ADDRESS, cnsa2: true })).toEqual(ADDRESS);
  });
});
