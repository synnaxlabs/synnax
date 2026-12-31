// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { beforeEach, describe, expect, it } from "vitest";

import { focusStart } from "@/util/focus";

describe("focusStart", () => {
  beforeEach(() => {
    window.location.hash = "";
    document.body.innerHTML = '<nav><a href="/reference/">Reference</a></nav>';
    document.querySelector("a")!.focus();
  });

  it("should take the focus from the link that the reader followed", () => {
    focusStart();
    expect(document.activeElement).toBe(document.body);
    expect(document.body.hasAttribute("tabindex")).toBe(false);
  });

  it("should leave the focus to the browser on a link to a heading", () => {
    window.location.hash = "#create";
    focusStart();
    expect(document.activeElement).toBe(document.querySelector("a"));
  });
});
