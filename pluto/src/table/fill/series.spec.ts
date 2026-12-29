// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Fill } from "@/table/fill";

// What follows a line: count texts, in order. A negative count goes the other way.
const follow = <T>(
  line: Fill.Line,
  count: number,
  after: (line: Fill.Line, index: number, cycle: number) => T,
): T[] => {
  const { length } = line;
  return Array.from({ length: Math.abs(count) }, (_, i) => {
    const cycle = Math.floor(i / length) + 1;
    return count > 0
      ? after(line, i % length, cycle)
      : after(line, length - 1 - (i % length), -cycle);
  });
};

describe("a series that a fill continues", () => {
  describe("namesAfter", () => {
    it.each<[string, Fill.Line, string[]]>([
      ["count up a lone name", ["ht_1"], ["ht_2", "ht_3", "ht_4"]],
      ["count up a lone name with a suffix", ["ht_1_cmd"], ["ht_2_cmd", "ht_3_cmd"]],
      ["keep the step of several", ["ht_1", "ht_3"], ["ht_5", "ht_7"]],
      ["count down", ["ht_9", "ht_7"], ["ht_5", "ht_3", "ht_1"]],
      ["keep leading zeros", ["ht_08", "ht_09"], ["ht_10", "ht_11"]],
      ["repeat a pattern", ["ht_1", "pt_1"], ["ht_2", "pt_2", "ht_3", "pt_3"]],
      [
        "keep the step in a pattern",
        ["ht_1", "pt_1", "ht_2", "pt_2"],
        ["ht_3", "pt_3", "ht_4", "pt_4"],
      ],
      ["keep the one number that stays", ["r1_c1", "r1_c2"], ["r1_c3", "r1_c4"]],
      ["pass over a cell with no name", ["ht_1", null, "ht_2"], ["ht_3"]],
      ["repeat a name with no number", ["chamber"], ["chamber", "chamber"]],
      ["repeat equal names", ["ht_1", "ht_1"], ["ht_1", "ht_1"]],
      ["repeat an uneven step", ["ht_1", "ht_2", "ht_4"], ["ht_1", "ht_2", "ht_4"]],
      ["repeat an ID", ["id_1234567890123456"], ["id_1234567890123456"]],
    ])("should %s", (_, line, expected) => {
      expect(follow(line, expected.length, Fill.namesAfter)).toEqual(
        expected.map((name) => [name]),
      );
    });

    it("should give a lone name one guess for each of its numbers", () => {
      expect(Fill.namesAfter(["r1_c1"], 0, 1)).toEqual(["r2_c1", "r1_c2"]);
      expect(Fill.namesAfter(["r1_c1"], 0, 2)).toEqual(["r3_c1", "r1_c3"]);
    });

    it("should go the other way, and stop at zero", () => {
      expect(follow(["ht_2"], -3, Fill.namesAfter)).toEqual([["ht_1"], ["ht_0"], []]);
      expect(follow(["ht_5", "ht_6"], -3, Fill.namesAfter)).toEqual([
        ["ht_4"],
        ["ht_3"],
        ["ht_2"],
      ]);
    });

    it("should have no name after a cell with none", () => {
      expect(Fill.namesAfter([null, "ht_1"], 0, 1)).toEqual([]);
    });
  });

  describe("textAfter", () => {
    it.each<[string, Fill.Line, string[]]>([
      ["repeat a lone number", ["5"], ["5", "5"]],
      ["keep the step of numbers", ["10", "20"], ["30", "40"]],
      ["keep the step of decimals", ["0.1", "0.2", "0.3"], ["0.4", "0.5", "0.6"]],
      ["go below zero", ["1", "-1"], ["-3", "-5"]],
      ["repeat an uneven step", ["1", "2", "4"], ["1", "2", "4"]],
      ["count up a name", ["Heater 1"], ["Heater 2", "Heater 3"]],
      ["count up the last number", ["Tank 1 PT 1"], ["Tank 1 PT 2"]],
      ["repeat words", ["Pressure", "Flow"], ["Pressure", "Flow", "Pressure"]],
      ["keep an empty text", [""], ["", ""]],
    ])("should %s", (_, line, expected) => {
      expect(follow(line, expected.length, Fill.textAfter)).toEqual(expected);
    });

    it.each<[string, string, string[]]>([
      ["a name", "Heater 1", ["Heater 0", "Heater 1"]],
      ["the last number of a name", "Tank 2 PT 1", ["Tank 2 PT 0", "Tank 2 PT 1"]],
      ["a name whose last number is zero", "Tank 2 PT 0", ["Tank 2 PT 0"]],
    ])("should count %s down to zero, then repeat it", (_, text, expected) => {
      expect(follow([text], -expected.length, Fill.textAfter)).toEqual(expected);
    });
  });
});
