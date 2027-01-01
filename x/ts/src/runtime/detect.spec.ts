// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it, vi } from "vitest";

import { runtime } from "@/runtime";

const stubPage = (): void => {
  const document = {};
  vi.stubGlobal("document", document);
  vi.stubGlobal("window", { document });
};

describe("usesNodeNetwork", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("should be true in Node.js", () => {
    expect(runtime.usesNodeNetwork()).toBe(true);
  });

  it("should be false in a page that also has Node.js APIs", () => {
    stubPage();
    expect(runtime.detect()).toEqual("node");
    expect(runtime.usesNodeNetwork()).toBe(false);
  });

  it("should be false in a page without Node.js APIs", () => {
    stubPage();
    vi.stubGlobal("process", undefined);
    expect(runtime.detect()).toEqual("browser");
    expect(runtime.usesNodeNetwork()).toBe(false);
  });

  it("should be false in a web worker", () => {
    vi.stubGlobal("process", undefined);
    expect(runtime.detect()).toEqual("webworker");
    expect(runtime.usesNodeNetwork()).toBe(false);
  });
});
