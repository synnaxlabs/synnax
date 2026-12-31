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

import { describe, expect, it } from "vitest";

const sheets = readdirSync(import.meta.dirname).filter((f) => f.endsWith(".css"));

describe("styles", () => {
  // A smooth jump takes seconds on a long post, and the browser runs it even when the
  // visitor asks for reduced motion.
  it.each(sheets)("should jump to a heading at once in %s", (sheet) => {
    const css = readFileSync(`${import.meta.dirname}/${sheet}`, "utf8");
    expect(css).not.toMatch(/scroll-behavior:\s*smooth/);
  });
});
