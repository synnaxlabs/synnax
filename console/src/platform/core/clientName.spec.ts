// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it, vi } from "vitest";

const engine = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "web" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, engine);
});

import { Core } from "@/platform/core";
import { pinOS } from "@/testutil/pinOS";

describe("Core.clientName", () => {
  const agent = window.navigator.userAgent;
  afterEach(() => {
    Object.defineProperty(window.navigator, "userAgent", {
      value: agent,
      configurable: true,
    });
    engine.engine = "web";
  });

  it("should name the desktop Console and its OS", () => {
    engine.engine = "tauri";
    pinOS("macOS");
    expect(Core.clientName()).toEqual("Console on macOS");
  });

  it("should name a Console in a browser", () => {
    pinOS("Windows");
    expect(Core.clientName()).toEqual("Console in a browser on Windows");
  });

  it("should leave out an OS that the user agent does not name", () => {
    Object.defineProperty(window.navigator, "userAgent", {
      value: "agent",
      configurable: true,
    });
    expect(Core.clientName()).toEqual("Console in a browser");
  });
});
