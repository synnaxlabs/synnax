// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const OPENER = "[data-mobile-open]";
const LOGO = "header .logo-link";
const DRAWER = ".mobile-drawer";
// The cookie card sits above the open menu, so both stay in use. The overlay takes
// clicks.
const REACHABLE = ".consent, .mobile-overlay";

/**
 * Makes the page around an element inert, so only the element takes focus and clicks.
 * Returns the function that undoes it.
 */
const isolate = (element: Element): (() => void) => {
  const isolated: Element[] = [];
  for (let el = element; el !== document.body; el = el.parentElement) {
    if (el.parentElement == null) break;
    for (const sibling of el.parentElement.children) {
      if (sibling === el || sibling.matches(`[inert], ${REACHABLE}`)) continue;
      sibling.setAttribute("inert", "");
      isolated.push(sibling);
    }
  }
  return () => isolated.forEach((el) => el.removeAttribute("inert"));
};

/**
 * Starts the mobile menu. Its buttons open and close the drawer, and Escape or a link
 * in it closes it. While it is open, focus stays in the drawer. Call it once per
 * document; it keeps working across page swaps.
 */
export const start = (): void => {
  let release: (() => void) | null = null;

  const setOpen = (open: boolean): void => {
    release?.();
    release = null;
    document.body.classList.toggle("mobile-menu-open", open);
    const drawer = document.querySelector(DRAWER);
    drawer?.classList.toggle("mobile-drawer--open", open);
    document
      .querySelector(".mobile-overlay")
      ?.classList.toggle("mobile-overlay--open", open);
    if (open && drawer != null) release = isolate(drawer);
  };

  const open = (): void => {
    setOpen(true);
    // The drawer is still off screen, and a scroll to it would move the page.
    document
      .querySelector<HTMLElement>(`${DRAWER} [data-mobile-close]`)
      ?.focus({ preventScroll: true });
  };

  const dismiss = (): void => {
    setOpen(false);
    document.querySelector<HTMLElement>(OPENER)?.focus({ preventScroll: true });
  };

  document.addEventListener("click", (e) => {
    if (!(e.target instanceof Element)) return;
    if (e.target.closest(OPENER) != null) open();
    else if (e.target.closest("[data-mobile-close]") != null) dismiss();
    // The link moves focus to its target.
    else if (e.target.closest(`${DRAWER} a[href]`) != null) setOpen(false);
  });
  document.addEventListener("keydown", ({ key, target }) => {
    if (key !== "Escape" || release == null) return;
    // A dialog that opens over the menu, such as search, closes alone.
    if (target instanceof Element && target.closest("dialog") != null) return;
    dismiss();
  });
  // A wider window hides the drawer, which must not leave the page inert.
  window.addEventListener("resize", () => {
    const drawer = document.querySelector(DRAWER);
    if (release == null || drawer == null) return;
    if (getComputedStyle(drawer).display !== "none") return;
    const held = drawer.contains(document.activeElement);
    setOpen(false);
    // The wide header has no menu button, so its logo takes the focus.
    if (held) document.querySelector<HTMLElement>(LOGO)?.focus({ preventScroll: true });
  });
  document.addEventListener("astro:after-swap", () => setOpen(false));
};
