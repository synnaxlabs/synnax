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

import { searchedText } from "@/log/aether/format";
import { formatEntry, type Lines } from "@/log/aether/layout";
import type { LogEntry } from "@/log/aether/telem/types";

const ENTRY: LogEntry = {
  channelKey: 1,
  timestamp: TimeStamp.seconds(5),
  value: "0.0",
};

const linesOf = (overrides: Partial<Lines> = {}): Lines => ({
  entries: [ENTRY],
  region: box.ZERO,
  charWidth: 1,
  lineHeight: 1,
  timestampPrecision: 2,
  channelNamesHidden: false,
  timestampsHidden: false,
  timeZone: "UTC",
  formats: {},
  displayNames: { "1": "Tank pressure", "2": "Press valve" },
  namePadding: { "1": "", "2": "  " },
  wideRows: new WeakMap(),
  ...overrides,
});

const columnsOf = ({ displayNames, namePadding, channelNamesHidden }: Lines) => ({
  formats: {},
  names: channelNamesHidden
    ? {}
    : Object.fromEntries(
        Object.entries(displayNames).map(([k, n]) => [k, n + namePadding[k]]),
      ),
});

describe("searchedText", () => {
  it("should hold the name column and the value", () => {
    const lines = linesOf();
    expect(searchedText(ENTRY, columnsOf(lines))).toBe("Tank pressure   0.0");
  });

  it("should hold only the value when the log hides the names", () => {
    const lines = linesOf({ channelNamesHidden: true });
    expect(searchedText(ENTRY, columnsOf(lines))).toBe("0.0");
  });

  it("should hold only the value of a continuation line", () => {
    const entry = { ...ENTRY, continuation: true };
    expect(searchedText(entry, columnsOf(linesOf()))).toBe("0.0");
  });

  it("should end the line the log draws", () => {
    for (const channelNamesHidden of [false, true])
      for (const timestampsHidden of [false, true])
        for (const continuation of [false, true]) {
          const lines = linesOf({ channelNamesHidden, timestampsHidden });
          const entry = { ...ENTRY, continuation };
          const { line } = formatEntry(lines, entry);
          expect(line.endsWith(searchedText(entry, columnsOf(lines)))).toBe(true);
        }
  });
});
