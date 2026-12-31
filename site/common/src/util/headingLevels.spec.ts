// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { markdownToHtml } from "satteri";
import { describe, expect, it } from "vitest";

import { headingLevels } from "./headingLevels";

const html = async (...headings: string[]): Promise<string> =>
  (await markdownToHtml(headings.join("\n\n"), { hastPlugins: [headingLevels] })).html;

/** Lists each heading with its `aria-level`, or null when its tag gives the level. */
const levels = async (...headings: string[]): Promise<[string, string | null][]> =>
  [...(await html(...headings)).matchAll(/<(h\d)(?: aria-level="(\d)")?>/g)].map(
    ([, tag, level]) => [tag, level ?? null],
  );

describe("headingLevels", () => {
  it("should leave headings that skip no level", async () => {
    expect(await html("## A", "### B", "#### C", "## D")).not.toContain("aria-level");
  });

  it("should raise each heading that skips a level", async () => {
    expect(await levels("## A", "#### B", "#### C", "## D", "#### E")).toEqual([
      ["h2", null],
      ["h4", "3"],
      ["h4", "3"],
      ["h2", null],
      ["h4", "3"],
    ]);
  });

  it("should count from the raised level below it", async () => {
    expect(await levels("## A", "#### B", "##### C", "### D", "#### E")).toEqual([
      ["h2", null],
      ["h4", "3"],
      ["h5", "4"],
      ["h3", null],
      ["h4", null],
    ]);
  });

  it("should start each document at the title", async () => {
    await html("## A", "### B");
    expect(await levels("#### C")).toEqual([["h4", "2"]]);
  });
});
