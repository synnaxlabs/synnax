// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  CONTENT_PADDING,
  layoutRows,
  type Lines,
  SCROLLBAR_WIDTH,
} from "@/log/aether/layout";
import type { LogEntry } from "@/log/aether/telem/types";

const createLines = (values: string[], columns: number): Lines => ({
  entries: values.map((value, i) => ({
    channelKey: 1,
    timestamp: TimeStamp.milliseconds(i),
    value,
  })),
  region: box.construct(
    { x: 0, y: 0 },
    { width: columns + CONTENT_PADDING * 2 + SCROLLBAR_WIDTH, height: 10_000 },
  ),
  charWidth: 1,
  lineHeight: 10,
  timestampPrecision: 0,
  channelNamesHidden: true,
  timestampsHidden: true,
  timeZone: "UTC",
  configs: {},
  channelDataTypes: {},
  displayNames: {},
  namePadding: {},
  wrapRows: new WeakMap(),
});

const rowsOf = (lines: Lines): string[] =>
  layoutRows(lines, lines.entries.length, 0).map((r) => r.value);

const wrap = (value: string, columns: number): string[] =>
  rowsOf(createLines([value], columns));

// A value narrower than 16 columns starts on the row below its prefix, so the specs
// use at least 16.
describe("layout", () => {
  describe("word wrap", () => {
    it("should break a value after the last space that fits", () => {
      expect(wrap("alpha beta gamma delta epsilon", 16)).toEqual([
        "alpha beta gamma ",
        "delta epsilon",
      ]);
    });

    it("should break a word that is longer than a row", () => {
      expect(wrap("abcdefghijklmnop0123456789", 16)).toEqual([
        "abcdefghijklmnop",
        "0123456789",
      ]);
    });

    it("should start a long word on a new row before it breaks", () => {
      expect(wrap("ab abcdefghijklmnop0123", 16)).toEqual([
        "ab ",
        "abcdefghijklmnop",
        "0123",
      ]);
    });

    it("should keep spaces that do not fit at the end of their row", () => {
      expect(wrap("abcdefghijklmnop   qrs", 16)).toEqual([
        "abcdefghijklmnop   ",
        "qrs",
      ]);
    });

    it("should break before a wide character that does not fit", () => {
      expect(wrap("ab 日本語日本語日本語", 16)).toEqual([
        "ab ",
        "日本語日本語日本",
        "語",
      ]);
    });

    it("should keep every character and fit each row at every width", () => {
      const value = Array.from({ length: 200 }, (_, i) => "w".repeat(i % 23)).join(" ");
      for (let columns = 16; columns <= 60; columns++) {
        const rows = wrap(value, columns);
        expect(rows.join("")).toBe(value);
        for (const row of rows) {
          expect(row).not.toBe("");
          expect(row.trimEnd().length).toBeLessThanOrEqual(columns);
        }
      }
    });

    it("should keep an empty value on one row beside a prefix wider than the log", () => {
      const lines: Lines = {
        ...createLines([""], 16),
        channelNamesHidden: false,
        displayNames: { "1": "n".repeat(30) },
        namePadding: { "1": "" },
      };
      expect(layoutRows(lines, 1, 0)).toHaveLength(1);
    });

    it("should wrap a wide value again when the width changes", () => {
      const lines = createLines(["日本語日本語日本語日"], 20);
      expect(rowsOf(lines)).toEqual(["日本語日本語日本語日"]);
      const narrow = { ...lines, region: createLines([], 16).region };
      expect(rowsOf(narrow)).toEqual(["日本語日本語日本", "語日"]);
      expect(rowsOf(lines)).toEqual(["日本語日本語日本語日"]);
    });

    it("should wrap the new value of a wide entry that fit on one row", () => {
      const lines = createLines(["日本語"], 16);
      expect(rowsOf(lines)).toEqual(["日本語"]);
      lines.entries[0].value = "日本語 日本語日本";
      expect(rowsOf(lines)).toEqual(["日本語 ", "日本語日本"]);
    });

    it("should wrap the new value of an entry again", () => {
      const lines = createLines(["alpha beta gamma delta"], 16);
      expect(rowsOf(lines)).toHaveLength(2);
      const entry: LogEntry = lines.entries[0];
      entry.value = "alpha beta gamma delta epsilon zeta eta theta";
      expect(rowsOf(lines)).toEqual([
        "alpha beta gamma ",
        "delta epsilon ",
        "zeta eta theta",
      ]);
    });
  });
});
