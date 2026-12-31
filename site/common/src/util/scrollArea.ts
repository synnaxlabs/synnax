// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const NAMES: Record<string, string> = {
  "pre.astro-code": "Code",
  ".table-wrapper": "Table",
};

const update = (area: Element, name: string): void => {
  if (area.scrollWidth > area.clientWidth) {
    area.setAttribute("tabindex", "0");
    area.setAttribute("role", "group");
    area.setAttribute("aria-label", name);
  } else
    for (const attribute of ["tabindex", "role", "aria-label"])
      area.removeAttribute(attribute);
};

/**
 * Lets the keyboard scroll each code block and table that is wider than its place on
 * the page. One that fits is no tab stop. Call it once; it follows page loads and
 * changes of size.
 */
export const startFocusingScrollAreas = (): void => {
  const names = new Map<Element, string>();
  const updateAll = (): void => names.forEach((name, area) => update(area, name));
  // A hidden area, as in a tab, reports a size when it shows.
  const observer = new ResizeObserver((entries) =>
    entries.forEach(({ target }) => update(target, names.get(target) ?? "")),
  );
  const scan = (): void => {
    observer.disconnect();
    names.clear();
    for (const [selector, name] of Object.entries(NAMES))
      for (const area of document.querySelectorAll(selector)) {
        names.set(area, name);
        observer.observe(area);
      }
  };
  scan();
  document.addEventListener("astro:page-load", scan);
  // The width of the text changes with its font, and the area's own size does not.
  document.fonts.ready.then(updateAll).catch(console.error);
};
