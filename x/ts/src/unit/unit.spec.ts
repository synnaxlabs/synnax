// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { readFileSync } from "node:fs";

import { describe, expect, it } from "vitest";

import { unit } from "@/unit";

// The Core gives the same answers. The canonical copies live in x/testdata/unit.
const readCases = <T>(file: string): T[] =>
  JSON.parse(
    readFileSync(new URL(`../../../testdata/unit/${file}`, import.meta.url), "utf-8"),
  ) as T[];

interface FindCase {
  name: string;
  text: string;
  symbol: string | null;
}

interface DifferCase {
  name: string;
  a: string;
  b: string;
  differ: boolean;
}

describe("unit", () => {
  describe("find", () => {
    it.each(readCases<FindCase>("find.json"))(
      "should give the shared answer for $name",
      ({ text, symbol }) => {
        expect(unit.find(text)?.symbol ?? null).toBe(symbol);
      },
    );
  });

  describe("differ", () => {
    it.each(readCases<DifferCase>("differ.json"))(
      "should give the shared answer for $name",
      ({ a, b, differ }) => {
        expect(unit.differ(a, b)).toBe(differ);
        expect(unit.differ(b, a)).toBe(differ);
      },
    );
  });
});
