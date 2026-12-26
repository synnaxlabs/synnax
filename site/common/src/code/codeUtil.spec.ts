// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment jsdom

import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { addCodeButtonListeners } from "./codeUtil";

const block = (id: string): string => `
  <div class="astro-code-wrapper" id="${id}">
    <button><span class="copy"></span><span class="check"></span></button>
    <pre><code>${id}</code></pre>
  </div>
`;

const icon = (id: string, name: "copy" | "check"): string =>
  document.querySelector<HTMLElement>(`#${id} .${name}`)!.style.display;

const copy = async (id: string): Promise<void> => {
  document.querySelector<HTMLButtonElement>(`#${id} button`)!.click();
  await vi.advanceTimersByTimeAsync(0);
};

describe("addCodeButtonListeners", () => {
  beforeAll(() => {
    vi.useFakeTimers();
    vi.stubGlobal("navigator", { clipboard: { writeText: async () => {} } });
    addCodeButtonListeners();
  });

  afterAll(() => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  beforeEach(() => {
    document.body.innerHTML = block("a") + block("b");
  });

  it("should show the check icon after a copy, then the copy icon again", async () => {
    await copy("a");
    expect(icon("a", "check")).toEqual("block");
    expect(icon("a", "copy")).toEqual("none");
    await vi.advanceTimersByTimeAsync(1000);
    expect(icon("a", "check")).toEqual("none");
    expect(icon("a", "copy")).toEqual("block");
  });

  it("should restore the copy icon of each block when two copy in quick turn", async () => {
    await copy("a");
    await vi.advanceTimersByTimeAsync(500);
    await copy("b");
    await vi.advanceTimersByTimeAsync(1000);
    expect(icon("a", "check")).toEqual("none");
    expect(icon("a", "copy")).toEqual("block");
    expect(icon("b", "check")).toEqual("none");
    expect(icon("b", "copy")).toEqual("block");
  });
});
