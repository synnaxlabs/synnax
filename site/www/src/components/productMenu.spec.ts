// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";

import { start } from "@/components/productMenu";

const get = (selector: string): HTMLElement =>
  document.querySelector<HTMLElement>(selector)!;

const closed = (): boolean => get(".nav-dropdown-wrap").hasAttribute("data-closed");

const escape = (): void => {
  fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
};

describe("productMenu", () => {
  beforeEach(() => {
    document.body.innerHTML = `
      <div class="nav-dropdown-wrap">
        <a class="nav-link" href="/#visualize">Product</a>
        <div class="product-dropdown"><a class="product-card" href="/#arc">Arc</a></div>
      </div>
      <a id="company" href="/company">Company</a>`;
    start();
  });

  it("should close on Escape and give focus back to its button", () => {
    get(".product-card").focus();
    escape();
    expect(closed()).toBe(true);
    expect(document.activeElement).toBe(get(".nav-link"));
  });

  it("should open again when the focus comes back", () => {
    get(".nav-link").focus();
    escape();
    get("#company").focus();
    expect(closed()).toBe(true);
    get(".nav-link").focus();
    expect(closed()).toBe(false);
  });

  it("should stay closed when the window loses the focus and gets it back", () => {
    get(".nav-link").focus();
    escape();
    fireEvent.focusOut(get(".nav-link"));
    fireEvent.focusIn(get(".nav-link"));
    expect(closed()).toBe(true);
  });

  it("should open again when the pointer comes back", () => {
    get(".nav-link").focus();
    escape();
    fireEvent.pointerEnter(get(".nav-dropdown-wrap"));
    expect(closed()).toBe(false);
  });

  it("should leave Escape alone while the menu is not open", () => {
    get("#company").focus();
    escape();
    expect(closed()).toBe(false);
    expect(document.activeElement).toBe(get("#company"));
  });

  it("should throw on a page without the menu", () => {
    document.body.innerHTML = "";
    expect(start).toThrow("the page has no .nav-dropdown-wrap");
  });
});
