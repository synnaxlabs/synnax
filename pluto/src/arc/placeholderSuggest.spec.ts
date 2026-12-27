// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Arc } from "@/arc";

interface TestCase {
  name: string;
  buffer: string;
  typed: string;
  expected: boolean;
}

const TEST_CASES: TestCase[] = [
  {
    name: "inside open f-string + open brace",
    buffer: 'f"hello {na',
    typed: "m",
    expected: true,
  },
  {
    name: "after closed brace, no longer in placeholder",
    buffer: 'f"hello {n}',
    typed: "o",
    expected: false,
  },
  {
    name: "inside f-string but no open brace",
    buffer: 'f"hello ',
    typed: "o",
    expected: false,
  },
  {
    name: "nested open brace counts as placeholder",
    buffer: 'f"a + {b + {c',
    typed: "d",
    expected: true,
  },
  {
    name: "typed char is `}` (not a word char)",
    buffer: 'f"hello {x',
    typed: "}",
    expected: false,
  },
  { name: "digit is a word char", buffer: 'f"hello {x', typed: "1", expected: true },
  {
    name: "underscore is a word char",
    buffer: 'f"hello {x',
    typed: "_",
    expected: true,
  },
  {
    name: "plain double-quoted string is not a format string",
    buffer: '"{x',
    typed: "y",
    expected: false,
  },
  { name: "empty buffer never matches", buffer: "", typed: "a", expected: false },
  {
    name: "typed empty string never fires",
    buffer: 'f"hello {x',
    typed: "",
    expected: false,
  },
  {
    name: "multi-char typed input never fires (paste)",
    buffer: 'f"hello {x',
    typed: "ab",
    expected: false,
  },
  {
    name: "space is not a word char",
    buffer: 'f"hello {x',
    typed: " ",
    expected: false,
  },
  {
    name: "caret on second line inside placeholder",
    buffer: "x = f`hi\n{na",
    typed: "m",
    expected: true,
  },
  {
    name: "closed placeholder followed by new open one",
    buffer: 'f"{a} {b',
    typed: "c",
    expected: true,
  },
  {
    name: "doubled open brace does not trigger",
    buffer: 'f"hello {{va',
    typed: "l",
    expected: false,
  },
  {
    name: "real placeholder after doubled brace still triggers",
    buffer: 'f"{{ {va',
    typed: "l",
    expected: true,
  },
  {
    name: "placeholder right after a doubled brace triggers",
    buffer: 'f"{{{va',
    typed: "l",
    expected: true,
  },
  {
    name: "two doubled braces do not trigger",
    buffer: 'f"{{{{va',
    typed: "l",
    expected: false,
  },
  {
    name: "backslash adjacent to placeholder triggers",
    buffer: 'rf"C:\\path\\{na',
    typed: "m",
    expected: true,
  },
  {
    name: "rf-prefixed string triggers",
    buffer: 'rf"path: {va',
    typed: "l",
    expected: true,
  },
  {
    name: "fr-prefixed string triggers",
    buffer: 'fr"path: {va',
    typed: "l",
    expected: true,
  },
  {
    name: "backtick f-string triggers",
    buffer: "f`report:\n  {va",
    typed: "l",
    expected: true,
  },
  {
    name: "r-prefixed (non-format) string does not trigger",
    buffer: 'r"path {va',
    typed: "l",
    expected: false,
  },
  {
    name: "double quote inside a backtick f-string",
    buffer: 'f`say "hi" {va',
    typed: "l",
    expected: true,
  },
  {
    name: "backtick inside a double-quoted f-string",
    buffer: 'f"run `cmd` {va',
    typed: "l",
    expected: true,
  },
  {
    name: "closed f-string before a plain backtick string does not trigger",
    buffer: 'x = f"a" + `b {va',
    typed: "l",
    expected: false,
  },
  {
    name: "f ending a word before a quote is not a prefix",
    buffer: 'x = "if" + `b {va',
    typed: "l",
    expected: false,
  },
  {
    name: "f before the closing quote of a plain string is not a prefix",
    buffer: 'x = "%f" + `v {va',
    typed: "l",
    expected: false,
  },
  {
    name: "f before a closing quote on an earlier line is not a prefix",
    buffer: 'x = "%f"\ny = `v {va',
    typed: "l",
    expected: false,
  },
  {
    name: "unclosed double-quoted f-string ends at the line break",
    buffer: 'x = f"a {b\ny = `v {va',
    typed: "l",
    expected: false,
  },
  {
    name: "quote in a comment does not open a string",
    buffer: '// "\nx = f"{va',
    typed: "l",
    expected: true,
  },
  {
    name: "f-string in a comment does not trigger",
    buffer: '// f"{va',
    typed: "l",
    expected: false,
  },
  {
    name: "escaped quote does not close an f-string",
    buffer: 'f"say \\"hi\\" {va',
    typed: "l",
    expected: true,
  },
];

describe("shouldTriggerSuggestion", () => {
  TEST_CASES.forEach(({ name, buffer, typed, expected }) =>
    it(name, () => {
      expect(Arc.shouldTriggerSuggestion(buffer, typed)).toBe(expected);
    }),
  );
});
