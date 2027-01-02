// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";

import { focusStart } from "@/util/focus";

// jsdom keeps the focus on an element that loses its tabindex, unlike a browser.
describe("focusStart", () => {
  beforeEach(() => {
    window.location.hash = "";
    document.body.innerHTML =
      '<nav><a href="/reference/">Reference</a></nav><h2 id="create">Create</h2>';
    document.querySelector("a")!.focus();
  });

  it("should take the focus from the link that the reader followed", () => {
    focusStart();
    expect(document.activeElement).toBe(document.body);
    expect(document.body.hasAttribute("tabindex")).toBe(false);
  });

  it("should start at the heading that the URL names", () => {
    window.location.hash = "#create";
    const heading = document.querySelector("h2")!;
    const focus = vi.spyOn(heading, "focus");
    focusStart();
    expect(focus).toHaveBeenCalledExactlyOnceWith({ preventScroll: true });
    expect(document.activeElement).not.toBe(document.querySelector("a"));
    expect(heading.hasAttribute("tabindex")).toBe(false);
  });

  it("should start at the top when no element has the name", () => {
    window.location.hash = "#gone";
    focusStart();
    expect(document.activeElement).toBe(document.body);
  });
});
