// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { table } from "@/table/aether";
import { telemTest } from "@/telem/aether/testutil";
import { mountCanvas, specTextRedraws } from "@/testutil/internal";
import { readout } from "@/vis/readout/aether";
import { canvasTest } from "@/vis/render/testutil";

const ROWS = 10;
const COLUMNS = 2;
const CELLS = ROWS * COLUMNS;
const CELL_WIDTH = 100;
const CELL_HEIGHT = 30;
const REGION = box.construct(0, 0, COLUMNS * CELL_WIDTH, ROWS * CELL_HEIGHT);
const lanes = (count: number, size: number) =>
  Array.from({ length: count }, (_, i) => ({ key: `${i}`, size }));
const STATE = {
  region: REGION,
  columns: lanes(COLUMNS, CELL_WIDTH),
  rows: lanes(ROWS, CELL_HEIGHT),
};
const KEY = `${table.Table.TYPE}-table`;

// mount draws a table of 20 readout cells on the real canvas and loop, then clears the
// stats of its first frame. colorOf gives the text color of each cell.
const mount = (colorOf: (i: number) => string | undefined = () => undefined) => {
  const m = mountCanvas({
    region: REGION,
    registry: { ...table.REGISTRY, ...readout.REGISTRY },
  });
  const path = [...m.path, "table"];
  m.stack.driver.update(path, table.Table.TYPE, STATE);
  const sources = Array.from({ length: CELLS }, (_, i) => {
    const source = telemTest.source<number>(0);
    const cell = [...path, `cell-${i}`];
    m.stack.driver.update(cell, table.Cell.TYPE, {
      column: `${i % COLUMNS}`,
      row: `${Math.floor(i / COLUMNS)}`,
    });
    m.stack.driver.update([...cell, `value-${i}`], readout.Numeric.TYPE, {
      box: box.construct(0, 0, CELL_WIDTH, CELL_HEIGHT),
      telem: telemTest.numberSourceSpec(source),
      precision: 0,
      clip: true,
      look: { size: 14, weight: 400, color: colorOf(i) },
    });
    return source;
  });
  m.frame();
  m.stats();
  m.recorder.clear();
  return {
    ...m,
    sources,
    hide: () =>
      m.stack.driver.update(path, table.Table.TYPE, { ...STATE, visible: false }),
    remove: () => m.stack.driver.delete(path),
  };
};

const writesTo = (calls: { op: string; args: unknown[] }[], prop: string): unknown[] =>
  calls.filter((c) => c.op === `set:${prop}`).map((c) => c.args[0]);

const TEXT_STYLE = ["font", "textAlign", "textBaseline", "fillStyle"];

const scrollOneRow = (m: ReturnType<typeof mount>): void =>
  m.stack.driver.update([...m.path, "table"], table.Table.TYPE, {
    ...STATE,
    scroll: { x: 0, y: 1 },
  });

describe("table render counts", () => {
  specTextRedraws({
    mount,
    key: KEY,
    count: CELLS,
    noun: "cell",
    resized: box.construct(0, 0, 400, 600),
  });

  it("should draw every cell when the table scrolls", () => {
    const m = mount();
    m.stack.driver.update([...m.path, "table"], table.Table.TYPE, {
      ...STATE,
      scroll: { x: 0, y: 1 },
    });
    m.frame();
    // The scroll moves the last row half out of view, so it still draws.
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ renders: 1, text: CELLS });
    expect(requests[KEY].passes).toEqual({
      upper2d: { renders: 1, cpu: expect.any(Number), text: CELLS },
    });
    expect(canvasTest.countGlyphs(m.recorder.upper2d.calls)).toBe(CELLS);
  });

  it("should write the text style that every cell shares once for each draw", () => {
    const m = mount();
    scrollOneRow(m);
    m.frame();
    const { calls } = m.recorder.upper2d;
    expect(canvasTest.countGlyphs(calls)).toBe(CELLS);
    for (const prop of TEXT_STYLE) expect(writesTo(calls, prop)).toHaveLength(1);
  });

  it("should write the color of a cell that differs from the other cells", () => {
    const red = "#ff0000";
    const m = mount((i) => (i === 3 ? red : undefined));
    scrollOneRow(m);
    m.frame();
    const { calls } = m.recorder.upper2d;
    const fills = writesTo(calls, "fillStyle");
    expect(fills).toHaveLength(2);
    expect(fills[1]).toContain("ff0000");
    // The red goes on before the fourth cell's glyph, and the restore after it brings
    // back the shared color without a write.
    const glyphs = calls.flatMap((c, i) => (c.op === "drawImage" ? [i] : []));
    const redAt = calls.findIndex(
      (c) => c.op === "set:fillStyle" && c.args[0] === fills[1],
    );
    expect(redAt).toBeGreaterThan(glyphs[2]);
    expect(redAt).toBeLessThan(glyphs[3]);
  });
});
