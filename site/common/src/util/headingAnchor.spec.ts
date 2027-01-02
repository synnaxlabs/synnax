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

import { bindHeadingAnchors } from "./headingAnchor";

describe("bindHeadingAnchors", () => {
  const writeText = vi.fn(async (_: string) => {});

  beforeEach(() => {
    writeText.mockClear();
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    window.history.replaceState(null, "", "/blog/a-post#before");
    document.body.innerHTML = `
      <h2 id="one">One</h2><a class="heading-anchor" href="#one">#</a>
      <h2 class="no-link">Two</h2><a class="heading-anchor" href="#two">#</a>
    `;
    bindHeadingAnchors();
  });

  const anchors = (): HTMLAnchorElement[] => [
    ...document.querySelectorAll<HTMLAnchorElement>(".heading-anchor"),
  ];

  it("should copy the URL of the heading without the hash of the page", () => {
    anchors()[0].click();
    expect(writeText).toHaveBeenCalledExactlyOnceWith(
      `${window.location.origin}/blog/a-post#one`,
    );
  });

  it("should hide the anchor of a heading that takes no link", () => {
    expect(anchors().map(({ style }) => style.display)).toEqual(["", "none"]);
  });
});
