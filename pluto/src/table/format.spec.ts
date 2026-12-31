// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { formatOf, type Look, lookOf, setCellLook } from "@/table/format";
import { LOOK } from "@/table/testutil";

const T = table.tableZ.parse({
  key: "00000000-0000-4000-8000-000000000001",
  name: "t",
  columns: [{}],
  rows: [{ key: "r", cells: [{ key: "a", config: { variant: "text" } }] }],
});

// Gives the cell of a table a look, as a dispatch does.
const lookLike = (t: table.Table, look: Look): table.Table => {
  const actions = setCellLook("r", t.rows[0].cells[0], look);
  const encoded = actions.map((action) => table.encode(t, action));
  return table.reduceAll(t, encoded).next;
};

describe("setCellLook", () => {
  const next = lookLike(T, LOOK);

  it("should give a cell the whole look of another", () => {
    expect(lookOf(next.rows[0].cells[0])).toEqual(LOOK);
    expect(formatOf(next)).toEqual([
      { key: "r", cells: [{ key: "a", borders: {}, ...LOOK }] },
    ]);
  });

  it("should clear what the other cell does not have", () => {
    expect(lookLike(next, {})).toEqual(T);
  });
});
