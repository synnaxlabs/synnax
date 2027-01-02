// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it, vi } from "vitest";

import { prefersReducedMotion, scrollBehavior } from "@/util";

const matchMedia = (matches: boolean) => (media: string) =>
  ({
    matches: matches && media === "(prefers-reduced-motion: reduce)",
  }) as MediaQueryList;

afterEach(() => vi.unstubAllGlobals());

describe("prefersReducedMotion", () => {
  it.each([true, false])("should follow the system setting: %s", (reduced) => {
    vi.stubGlobal("matchMedia", matchMedia(reduced));
    expect(prefersReducedMotion()).toBe(reduced);
  });

  it("should be false when the window cannot match media", () => {
    vi.stubGlobal("matchMedia", undefined);
    expect(prefersReducedMotion()).toBe(false);
  });
});

describe("scrollBehavior", () => {
  it("should scroll smoothly when the user does not reduce motion", () => {
    vi.stubGlobal("matchMedia", matchMedia(false));
    expect(scrollBehavior()).toBe("smooth");
  });

  it("should scroll at once when the user reduces motion", () => {
    vi.stubGlobal("matchMedia", matchMedia(true));
    expect(scrollBehavior()).toBe("instant");
  });

  it("should scroll smoothly when the window cannot match media", () => {
    vi.stubGlobal("matchMedia", undefined);
    expect(scrollBehavior()).toBe("smooth");
  });
});
