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

// The Core gives the same answers. The canonical copy lives in x/testdata/unit.
const CASES_URL = new URL("../../../testdata/unit/differ.json", import.meta.url);

interface Case {
  name: string;
  a: string;
  b: string;
  differ: boolean;
}

const cases = JSON.parse(readFileSync(CASES_URL, "utf-8")) as Case[];

describe("unit", () => {
  describe("differ", () => {
    it.each(cases)("should give the shared answer for $name", ({ a, b, differ }) => {
      expect(unit.differ(a, b)).toBe(differ);
      expect(unit.differ(b, a)).toBe(differ);
    });
  });
});
