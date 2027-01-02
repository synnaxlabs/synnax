// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// @vitest-environment node

import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";

import { describe, expect, it } from "vitest";

const WWW = path.resolve(import.meta.dirname, "..");
const COMMON = path.resolve(WWW, "../../common/src");
const THEME = path.resolve(WWW, "../../../lyra/src/theming");

/** Lists the files under a folder that can hold CSS. */
const styled = (dir: string): string[] =>
  readdirSync(dir, { recursive: true, encoding: "utf8" })
    .filter((file) => /\.(css|astro)$/.test(file))
    .map((file) => path.join(dir, file));

describe("styles", () => {
  // A smooth jump takes seconds on a long post.
  it.each([
    ["the website", WWW],
    ["site/common", COMMON],
    ["the Lyra theme", THEME],
  ])("should jump to a heading at once in %s", (_, dir) => {
    const files = styled(dir);
    expect(files.length).toBeGreaterThan(0);
    const smooth = files.filter((file) =>
      /scroll-behavior:\s*smooth/.test(readFileSync(file, "utf8")),
    );
    expect(smooth).toEqual([]);
  });
});
