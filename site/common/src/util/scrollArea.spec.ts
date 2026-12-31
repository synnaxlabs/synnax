// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { startFocusingScrollAreas } from "./scrollArea";

const get = (id: string): HTMLElement => document.getElementById(id)!;

// jsdom has no layout, so each area gets its widths here.
const size = (id: string, content: number, width: number): void => {
  Object.defineProperties(get(id), {
    scrollWidth: { value: content, configurable: true },
    clientWidth: { value: width, configurable: true },
  });
};

const state = (id: string): (string | null)[] =>
  ["tabindex", "role", "aria-label"].map((name) => get(id).getAttribute(name));

const STOP = ["0", "group"];
const NONE = [null, null, null];

describe("startFocusingScrollAreas", () => {
  let observed: Set<Element>;
  let resize: () => void;

  beforeEach(() => {
    observed = new Set();
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(callback: (entries: { target: Element }[]) => void) {
          resize = () => callback([...observed].map((target) => ({ target })));
        }
        observe = (el: Element) => observed.add(el);
        disconnect = () => observed.clear();
      },
    );
    Object.assign(document, { fonts: { ready: Promise.resolve() } });
    document.body.innerHTML = `
      <pre id="wide" class="astro-code"><code>long</code></pre>
      <pre id="short" class="astro-code" tabindex="0"><code>short</code></pre>
      <div id="table" class="table-wrapper"><table></table></div>`;
    size("wide", 900, 300);
    size("short", 300, 300);
    size("table", 900, 300);
    startFocusingScrollAreas();
    resize();
  });

  afterEach(() => vi.unstubAllGlobals());

  it("should let the keyboard reach an area that scrolls", () => {
    expect(state("wide")).toEqual([...STOP, "Code"]);
    expect(state("table")).toEqual([...STOP, "Table"]);
  });

  it("should make no tab stop of an area that fits", () => {
    expect(state("short")).toEqual(NONE);
  });

  it("should follow a change of size", () => {
    size("wide", 900, 1000);
    size("short", 300, 200);
    resize();
    expect(state("wide")).toEqual(NONE);
    expect(state("short")).toEqual([...STOP, "Code"]);
  });

  it("should follow a page load", () => {
    document.body.innerHTML = '<pre id="next" class="astro-code"></pre>';
    size("next", 900, 300);
    document.dispatchEvent(new Event("astro:page-load"));
    resize();
    expect(observed.size).toBe(1);
    expect(state("next")).toEqual([...STOP, "Code"]);
  });
});
