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

import { stateClasses } from "./index.js";

const process = (css: string): string =>
  postcss([stateClasses()]).process(css, { from: undefined }).css;

describe("stateClasses", () => {
  it.each([
    [".a:not(:focus-within).b .c {}", ".a:not(.a:where(:focus-within.a)).b .c {}"],
    [":not(:active).a .c {}", ":not(.a:where(:active.a)).a .c {}"],
    [
      ".x > .a:is(:hover, :focus-within, [data-open]) .c {}",
      ".x > .a:is(:hover, .a:where(:focus-within.a), [data-open]) .c {}",
    ],
    [
      ".a:is(:focus-within, .b .d) .c {}",
      ".a:is(.a:where(:focus-within.a), .b .d) .c {}",
    ],
    [".b, .a:not(:active) .c {}", ".b, .a:not(.a:where(:active.a)) .c {}"],
    [".a:not(:is(:active)) .c {}", ".a:not(:is(.a:where(:active.a))) .c {}"],
  ])("should name the class of the element in %s", (css, expected) => {
    expect(process(css)).toEqual(expected);
  });

  it.each([
    [".x .a { &:focus-within .c {} }", ".x .a { &.a:where(:focus-within.a) .c {} }"],
    [
      ".x { & .a { &:not(:active) .c {} } }",
      ".x { & .a { &:not(.a:where(:active.a)) .c {} } }",
    ],
    [
      ".x .a { &:hover { &:active .c {} } }",
      ".x .a { &:hover { &.a:where(:active.a) .c {} } }",
    ],
  ])("should name the class of the parent rule in %s", (css, expected) => {
    expect(process(css)).toEqual(expected);
  });

  it.each([
    ".a:focus-within .c {}",
    "button:active .c {}",
    ".a:not(.b:focus-within) .c {}",
    ".a:is(:hover, :focus-visible) .c {}",
    ".a:not(:active .b) .c {}",
    ".a:has(:focus-within) .c {}",
    ":not(:focus-within) .c {}",
    ".x .a, .b { &:focus-within .c {} }",
    ".x .a { &::-webkit-slider-thumb:active {} }",
    ".a::part(b):not(:active) {}",
  ])("should leave %s as it is", (css) => {
    expect(process(css)).toEqual(css);
  });
});
