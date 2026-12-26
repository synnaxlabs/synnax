// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import postcss from "postcss";
import { describe, expect, it } from "vitest";

import { fix } from "./scheme";

const run = (css: string): string =>
  postcss([fix("dark")])
    .process(css, { from: undefined })
    .css.replace(/\s+/g, " ")
    .trim();

describe("fix", () => {
  it("should always apply the rules of its scheme", () => {
    expect(run("@media (prefers-color-scheme: dark) { a { color: red } }")).toBe(
      "a { color: red }",
    );
  });

  it("should drop the rules of the other scheme", () => {
    const css =
      "@media (prefers-color-scheme: light) { a { color: red } } b { top: 0 }";
    expect(run(css)).toBe("b { top: 0 }");
  });

  it("should fix a query nested in a rule", () => {
    const css = "a { top: 0; @media (prefers-color-scheme: dark) { top: 1px } }";
    expect(run(css)).toBe("a { top: 0; top: 1px }");
  });

  it("should leave other media queries alone", () => {
    const css = "@media (width <= 800px) { a { top: 0 } }";
    expect(run(css)).toBe(css);
  });

  it("should fail on a query that joins the scheme with another condition", () => {
    expect(() =>
      run("@media (prefers-color-scheme: dark) and (width > 1px) { a { top: 0 } }"),
    ).toThrow("cannot fix the color scheme");
  });
});
