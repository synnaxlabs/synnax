// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const MENU = ".nav-dropdown-wrap";
const LINK = ".nav-link";
const CLOSED = "data-closed";

/**
 * Lets Escape close the product menu, which CSS opens on hover and on focus. Focus in
 * the menu goes back to its button. The menu can open again once the pointer or the
 * focus comes back to it.
 */
export const start = (): void => {
  const menu = document.querySelector<HTMLElement>(MENU);
  if (menu == null) throw new Error(`the page has no ${MENU}`);
  const reopen = (): void => menu.removeAttribute(CLOSED);
  menu.addEventListener("pointerenter", reopen);
  let focused = false;
  menu.addEventListener("focusin", () => {
    if (!focused) reopen();
    focused = true;
  });
  // A window that loses the focus keeps its active element, and gives it focus again.
  menu.addEventListener("focusout", () => {
    focused = menu.contains(document.activeElement);
  });
  document.addEventListener("keydown", ({ key }) => {
    if (key !== "Escape" || !menu.matches(":is(:hover, :focus-within)")) return;
    // Before the menu closes, because focus that moves to the button opens it.
    if (menu.contains(document.activeElement))
      menu.querySelector<HTMLElement>(LINK)?.focus();
    menu.setAttribute(CLOSED, "");
  });
};
