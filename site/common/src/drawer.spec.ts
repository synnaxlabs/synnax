// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { afterEach, beforeAll, describe, expect, it } from "vitest";

import { start } from "./drawer";

// Mirrors the markup of MenuButton.astro and Drawer.astro in the header of a page.
const PAGE = `
  <header>
    <a class="logo-link" href="/">Synnax</a>
    <button class="mobile-menu-btn" data-mobile-open><span></span></button>
    <div class="mobile-overlay" data-mobile-close></div>
    <nav class="mobile-drawer">
      <button class="mobile-close-btn" data-mobile-close></button>
      <a href="/reference/">Reference</a>
      <span class="label">Reference</span>
    </nav>
  </header>
  <main></main>
  <aside inert></aside>
  <div class="consent"></div>
`;

const click = (selector: string): void =>
  (document.querySelector(selector) as HTMLElement).click();

const press = (key: string): boolean =>
  document.dispatchEvent(new KeyboardEvent("keydown", { key }));

const inert = (selector: string): boolean =>
  document.querySelector(selector)!.hasAttribute("inert");

const open = (): boolean => document.body.classList.contains("mobile-menu-open");

describe("mobile menu", () => {
  beforeAll(() => start());

  // Closes the menu, so the next spec does not release the page of this one.
  afterEach(() => document.dispatchEvent(new Event("astro:after-swap")));

  const show = (): void => {
    document.body.className = "";
    document.body.innerHTML = PAGE;
    click(".mobile-menu-btn span");
  };

  it("should open the drawer and overlay from the menu button", () => {
    show();
    expect(open()).toBe(true);
    expect(document.querySelector(".mobile-drawer")?.classList).toContain(
      "mobile-drawer--open",
    );
    expect(document.querySelector(".mobile-overlay")?.classList).toContain(
      "mobile-overlay--open",
    );
  });

  it("should close from the close button", () => {
    show();
    click(".mobile-close-btn");
    expect(open()).toBe(false);
  });

  it("should close from the overlay", () => {
    show();
    click(".mobile-overlay");
    expect(open()).toBe(false);
  });

  it("should close when a link in the drawer is followed", () => {
    show();
    document
      .querySelector(".mobile-drawer a")
      ?.addEventListener("click", (e) => e.preventDefault());
    click(".mobile-drawer a");
    expect(open()).toBe(false);
  });

  it("should stay open on a click inside the drawer that is not a link", () => {
    show();
    click(".mobile-drawer .label");
    expect(open()).toBe(true);
  });

  it("should close after a page swap", () => {
    show();
    document.dispatchEvent(new Event("astro:after-swap"));
    expect(open()).toBe(false);
  });

  it("should close when the window grows past the menu", () => {
    show();
    window.dispatchEvent(new Event("resize"));
    expect(open()).toBe(true);
    (document.querySelector(".mobile-drawer") as HTMLElement).style.display = "none";
    window.dispatchEvent(new Event("resize"));
    expect(open()).toBe(false);
    expect(inert("main")).toBe(false);
  });

  it("should stay open when Escape closes a dialog over it", () => {
    show();
    const dialog = document.createElement("dialog");
    dialog.innerHTML = "<input>";
    document.body.append(dialog);
    dialog
      .querySelector("input")!
      .dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(open()).toBe(true);
  });

  describe("focus", () => {
    it("should move to the close button on open", () => {
      show();
      expect(document.activeElement?.className).toBe("mobile-close-btn");
    });

    it("should stay in the menu and the cookie card while open", () => {
      show();
      expect([".logo-link", ".mobile-menu-btn", "main"].map(inert)).toEqual([
        true,
        true,
        true,
      ]);
      expect([".mobile-drawer", "header", ".consent"].map(inert)).toEqual([
        false,
        false,
        false,
      ]);
    });

    it("should reach the page again after a close", () => {
      show();
      click(".mobile-close-btn");
      expect([".logo-link", ".mobile-menu-btn", "main"].map(inert)).toEqual([
        false,
        false,
        false,
      ]);
    });

    it("should leave an element inert that was so before", () => {
      show();
      click(".mobile-close-btn");
      expect(inert("aside")).toBe(true);
    });

    it("should return to the menu button on close", () => {
      show();
      click(".mobile-close-btn");
      expect(document.activeElement?.className).toBe("mobile-menu-btn");
    });

    it("should move to the logo when the window grows past the menu", () => {
      show();
      (document.querySelector(".mobile-drawer") as HTMLElement).style.display = "none";
      window.dispatchEvent(new Event("resize"));
      expect(document.activeElement?.className).toBe("logo-link");
    });

    it("should return to the menu button on Escape", () => {
      show();
      press("Escape");
      expect(open()).toBe(false);
      expect(document.activeElement?.className).toBe("mobile-menu-btn");
    });

    it("should not move on Escape while the menu is closed", () => {
      show();
      click(".mobile-close-btn");
      (document.querySelector(".logo-link") as HTMLElement).focus();
      press("Escape");
      expect(document.activeElement?.className).toBe("logo-link");
    });
  });
});
