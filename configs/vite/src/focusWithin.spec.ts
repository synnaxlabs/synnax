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

import { focusWithin } from "./index.js";

const process = (css: string): string =>
  postcss([focusWithin()])
    .process(css, { from: undefined })
    .css.replace(/\s+/g, " ")
    .trim();

describe("focusWithin", () => {
  it.each([
    [".a:not(:focus-within).b .c {}", ":where(.a):not(:focus-within.a).b .c {}"],
    [
      ".x > .a:is(:hover, :focus-within, [data-open]) .c {}",
      ".x > :where(.a):is(:hover.a, :focus-within.a, [data-open].a) .c {}",
    ],
    [".b, .a:not(:focus-within) .c {}", ".b, :where(.a):not(:focus-within.a) .c {}"],
  ])("should name the class inside the parentheses of %s", (css, expected) => {
    expect(process(css)).toEqual(expected);
  });

  it.each([
    ".a:focus-within .c {}",
    ".a:not(.b:focus-within) .c {}",
    ".a:is(:hover, :focus-visible) .c {}",
    ".a:is(:focus-within, .b .d) .c {}",
    ":not(:focus-within) .c {}",
    ".x .a, .b { &:focus-within .c {} }",
    ".x .a { .y &:focus-within .c {} }",
  ])("should leave %s as it is", (css) => {
    expect(process(css)).toEqual(css);
  });

  it("should move a rule out of a parent that has an implied ancestor", () => {
    expect(process(".x { .a { &:focus-within .c {} } }")).toEqual(
      ".x { .a { } .a:focus-within .c {} }",
    );
  });

  it("should move a nested rule up to the class that its parent names", () => {
    expect(
      process(
        ".x { & .a { color: red; &:hover, &:focus-within .c { color: blue; } } }",
      ),
    ).toEqual(
      ".x { & .a { color: red } } .x .a:hover, .x .a:focus-within .c { color: blue; }",
    );
  });

  it("should keep the order of the rules around a rule that moves up", () => {
    expect(
      process(
        ".x .a { & .b { top: 0; } &:focus-within .c { top: 1px; } & .d { top: 2px; } }",
      ),
    ).toEqual(
      ".x .a { & .b { top: 0; } } .x .a:focus-within .c { top: 1px; }.x .a { & .d { top: 2px; } }",
    );
  });
});
