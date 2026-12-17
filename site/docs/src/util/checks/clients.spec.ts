// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import type { Context, Source } from "@/util/checks/check";
import { clients } from "@/util/checks/clients";

// No page source exists for this route, so warnings carry the bare route.
const ROUTE = "/spec/clients";

const block = (tabs: string[], notes: Record<string, string> = {}): string =>
  [
    '<div class="lyra-tabs" data-tabs-query="client">',
    ...tabs.map((t) => `<button role="tab" data-tab-key="${t}">${t}</button>`),
    ...Object.entries(notes).map(
      ([k, text]) =>
        `<div data-tabs-missing="${k}" hidden=""><div class="lyra-note">` +
        `<svg></svg><div class="note__body">${text}</div></div></div>`,
    ),
    "</div>",
  ].join("");

const run = async (html: string): Promise<string[]> => {
  const check = clients();
  check.page?.({ route: ROUTE, html });
  const found: string[] = [];
  const warn = (message: string, _: Source | null): number => found.push(message);
  await check.finish?.(
    { warn } as unknown as Context,
    () => {},
    () => {},
  );
  return found;
};

describe("clients", () => {
  it("should accept a block that fills Console, Python, and TypeScript", async () => {
    expect(await run(block(["console", "python", "typescript"]))).toEqual([]);
  });

  it("should accept a missing client with a reason", async () => {
    const html = block(["python", "typescript"], {
      console: "Not available in Console. The Console cannot import samples.",
    });
    expect(await run(html)).toEqual([]);
  });

  it("should warn for each block that leaves out a client with no reason", async () => {
    const html =
      block(["console", "python", "typescript"]) +
      block(["python"], { console: "Not available in Console.", typescript: "" });
    expect(await run(html)).toEqual([
      `${ROUTE} - no reason for missing console, typescript`,
    ]);
  });

  it("should not ask for a reason for Arc", async () => {
    const html = block(["console", "python", "typescript"], {
      arc: "Not available in Arc.",
    });
    expect(await run(html)).toEqual([]);
  });

  it("should ignore the page picker", async () => {
    const picker =
      '<div data-tabs-query="client" data-tabs-picker="">' +
      '<button data-tab-key="python">Python</button></div>';
    expect(await run(picker)).toEqual([]);
  });
});
