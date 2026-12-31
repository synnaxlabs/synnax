// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { search } from "@/search";

const marked = (text: string, term: string): string[] =>
  search
    .words(text, term)
    .map(({ index, matched }) => text.slice(index, index + matched));

describe("Check: the words that a term marks", () => {
  it("should mark only the start for a prefix that is also one edit away", () => {
    expect(marked("press", "pres")).toEqual(["pres"]);
  });

  it("should mark a whole word one rune shorter than a word of the term", () => {
    expect(marked("inlet pres", "press")).toEqual(["", "pres"]);
    expect(search.matches("inlet pres", "press")).toBe(true);
  });

  it("should mark no word for a word of the term past the 64th", () => {
    const term = `${"q ".repeat(64)}press`;
    expect(marked("pressure", term)).toEqual([""]);
    expect(search.matches("pressure", term)).toBe(false);
  });

  it("should mark the same words in any case of the term", () => {
    expect(marked("Inlet_Pressure", "PRES")).toEqual(["", "Pres"]);
  });
});
