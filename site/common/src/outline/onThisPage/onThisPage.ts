// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const ACTIVE_CLASS = "active";
// Marks an outline menu; the value selects the headings its entries link to.
const MENU = "[data-outline]";
// A bar that holds a menu in a popover panel, and names the entry being read.
const BAR = "[data-outline-bar]";
const CURRENT = "[data-outline-current]";
const LABEL = "[data-item-label]";
// A heading this close to the top of the viewport counts as the one being read.
const READING_LINE = 120;
const READING_LIMIT = 150;

// A heading the outline does not list, such as the title of a component, never counts.
const findReading = (selector: string, listed: ReadonlySet<string>): string | null => {
  const headings = [...document.querySelectorAll(selector)].filter(
    (heading) => listed.has(heading.id) && heading.closest("[hidden]") == null,
  );
  let reading: Element | null = null;
  let closest = Infinity;
  for (const heading of headings) {
    const { top, height } = heading.getBoundingClientRect();
    const distance = Math.abs(top - READING_LINE);
    if (top <= READING_LIMIT && top > -height && distance < closest) {
      closest = distance;
      reading = heading;
    }
  }
  if (reading == null)
    for (const heading of headings)
      if (heading.getBoundingClientRect().top < READING_LIMIT) reading = heading;
  return reading?.id ?? null;
};

const follow = (
  menu: HTMLElement,
  signal: AbortSignal,
  tabsEvent: string | undefined,
): void => {
  const headings = menu.dataset.outline ?? "";
  const items = [...menu.querySelectorAll<HTMLAnchorElement>("[data-item-key]")];
  const listed = new Set(items.map((item) => item.dataset.itemKey ?? ""));
  const indicator = menu.querySelector<HTMLElement>("[data-outline-indicator]");
  const current = menu.closest(BAR)?.querySelector(CURRENT);
  const panel = menu.closest<HTMLElement>("[popover]");
  let group: HTMLDetailsElement | null = null;

  // Above the first entry's heading, the first entry is the one being read.
  const activate = (id: string | null): HTMLElement | undefined => {
    const active =
      items.find((item) => item.dataset.itemKey === id) ??
      items.find((item) => !item.hidden);
    if (active == null) return;
    for (const item of items) item.classList.toggle(ACTIVE_CLASS, item === active);
    // A group the reader closes stays closed until reading moves to another group.
    const reading = active.closest("details");
    if (reading !== group) {
      group = reading;
      if (reading != null) reading.open = true;
    }
    const label = active.querySelector(LABEL);
    if (current != null && label != null)
      current.replaceChildren(...label.cloneNode(true).childNodes);
    if (indicator != null && active.closest("details:not([open])") != null)
      indicator.style.opacity = "0";
    else if (indicator != null) {
      indicator.style.transform = `translateY(${active.offsetTop}px)`;
      indicator.style.height = `${active.offsetHeight}px`;
      indicator.style.opacity = "1";
    }
    return active;
  };

  const activateReading = (): HTMLElement | undefined =>
    activate(findReading(headings, listed));

  const hideTabbedAway = (): void => {
    for (const item of items) {
      const heading = document.getElementById(item.dataset.itemKey ?? "");
      item.hidden = heading?.closest("[hidden]") != null;
    }
    activateReading();
  };

  hideTabbedAway();
  if (tabsEvent != null)
    document.addEventListener(tabsEvent, hideTabbedAway, { signal });
  window.addEventListener("scroll", activateReading, {
    passive: true,
    signal,
  });
  menu.addEventListener(
    "click",
    (e) => {
      if (!(e.target instanceof Element)) return;
      const item = e.target.closest<HTMLElement>("[data-item-key]");
      if (item == null) return;
      activate(item.dataset.itemKey ?? null);
      panel?.hidePopover();
    },
    { signal },
  );
  // Opening or closing a group moves the entries below it.
  menu.addEventListener("toggle", activateReading, {
    capture: true,
    signal,
  });
  // A closed panel lays out nothing, so the indicator is placed again once it opens,
  // with the entry being read in the middle of the panel.
  panel?.addEventListener(
    "toggle",
    (e) => {
      if (!(e instanceof ToggleEvent) || e.newState !== "open") return;
      const active = activateReading();
      if (active == null) return;
      panel.scrollTop = menu.offsetTop + active.offsetTop - panel.clientHeight / 2;
    },
    { signal },
  );
};

/**
 * Starts marking the heading being read in each outline menu of the page, opening the
 * `details` group that holds its entry, and hiding entries for headings in hidden tab
 * panels. Call it once, before the tabs script starts; it follows page swaps by itself.
 * @param tabsEvent - The document event that reports a tab change, on a site with tabs.
 */
export const start = (tabsEvent?: string): void => {
  let bound: AbortController | null = null;

  const bind = (): void => {
    bound?.abort();
    bound = new AbortController();
    const { signal } = bound;
    for (const menu of document.querySelectorAll<HTMLElement>(MENU))
      follow(menu, signal, tabsEvent);
  };

  document.addEventListener("astro:after-swap", bind);
  bind();
};
