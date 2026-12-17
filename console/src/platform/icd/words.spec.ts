// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

const createEntry = (key: string, value: number): enumeration.Entry => ({
  key,
  name: key,
  value,
  abnormal: false,
});

describe("remapWords", () => {
  const from = [
    createEntry("closed", 0),
    createEntry("open", 1),
    createEntry("half", 0.5),
  ];
  const to = [createEntry("shut", 0), createEntry("opened", 1)];

  it("should move each word to the entry with its value, in order", () => {
    expect(
      ICD.remapWords(
        [
          { text: "OPEN", entry: "open" },
          { text: "SHUT", entry: "closed" },
          { text: "OPENED", entry: "open" },
        ],
        from,
        to,
      ),
    ).toEqual([
      { text: "OPEN", entry: "opened" },
      { text: "SHUT", entry: "shut" },
      { text: "OPENED", entry: "opened" },
    ]);
  });

  it("should drop a word whose value the new enumeration lacks", () => {
    expect(
      ICD.remapWords(
        [
          { text: "MID", entry: "half" },
          { text: "OPEN", entry: "open" },
        ],
        from,
        to,
      ),
    ).toEqual([{ text: "OPEN", entry: "opened" }]);
  });

  it("should drop a word whose entry the old enumeration lacks", () => {
    expect(ICD.remapWords([{ text: "STUCK", entry: "stuck" }], from, to)).toEqual([]);
  });
});

describe("wordOf", () => {
  const entries = [createEntry("low", 1), createEntry("high", 2)];
  const words = [
    { text: "2", entry: "low" },
    { text: "1", entry: "high" },
    { text: "HI", entry: "high" },
  ];

  it("should give the first word of the entry with the value", () => {
    expect(ICD.wordOf(words, entries, 2)).toBe("1");
  });

  it("should give nothing for a value that no entry has", () => {
    expect(ICD.wordOf(words, entries, 3)).toBeUndefined();
  });

  it("should give nothing for an entry with no word", () => {
    expect(ICD.wordOf([{ text: "2", entry: "low" }], entries, 2)).toBeUndefined();
  });
});
