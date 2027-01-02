// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
import { box, color, type direction, xy } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { renderHook } from "@testing-library/react";

import type { Borders } from "@/table/borders";
import { useDrawn, type UseDrawnReturn } from "@/table/drawn";
import { formatOf, type Look } from "@/table/format";
import { Frozen } from "@/table/frozen";
import { Merge } from "@/table/merge";
import type { Move } from "@/table/move";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";

/**
 * @returns a table of the cells, with columns of the width. Cells are named by their
 * column letter and row number, such as b2.
 */
export const createTable = (rows: object[][], width: number): table.Table =>
  table.tableZ.parse({
    key: "00000000-0000-4000-8000-000000000001",
    name: "t",
    columns: rows[0].map((_, x) => ({ key: `c${x}`, size: width })),
    rows: rows.map((cells, y) => ({
      key: `r${y}`,
      size: 40,
      cells: cells.map((cell, x) => ({ key: `${"abcdef"[x]}${y + 1}`, ...cell })),
    })),
  });

/** @returns the element that the selector selects. */
export const get = <E extends Element = HTMLElement>(selector: string): E => {
  const el = document.querySelector<E>(selector);
  assertDefined(el, `${selector} did not render`);
  return el;
};

/** @returns the element that scrolls the table. */
export const view = (): Element => get(".pluto-table-surface__scroll");

/** Resolves after the browser draws two frames. */
export const nextFrame = async (): Promise<void> =>
  await new Promise((resolve) => {
    requestAnimationFrame(() => requestAnimationFrame(() => resolve()));
  });

/** Scrolls the table to the offset, then waits for it to draw. */
export const scrollTo = async (x: number, y: number): Promise<void> => {
  view().scrollTo(x, y);
  await nextFrame();
};

/** The fields of a press of the primary pointer. */
export const POINTER = { pointerId: 1, button: 0, buttons: 1, isPrimary: true };

/** @returns a point in the space that shows the table, for a pointer event. */
export const at = (left: number, top: number): { clientX: number; clientY: number } => {
  const { x, y } = box.topLeft(box.construct(view()));
  return { clientX: x + left, clientY: y + top };
};

const STREAM_VALUE_TYPE = telem.streamChannelValue({ channel: 0 }).type;

/** A look with every field, so a spec that uses it covers a field that a cell gains. */
export const LOOK: Required<Look> = {
  fillColor: { type: "fixed", value: color.construct("#ff0000") },
  align: { x: "right", y: "top" },
};

/**
 * Serves each channel a value, so a readout cell shows text. A cell with no text draws
 * nothing.
 */
export class ValueFactory implements telem.Factory {
  type = "remote";

  create(spec: telem.Spec): telem.Telem | null {
    if (spec.type !== STREAM_VALUE_TYPE) return null;
    return telemTest.source<number>(1);
  }
}

type Lanes = Array<Array<ReturnType<Borders.Strokes["at"]>>>;

/** @returns what every edge of a table draws, by the index and then the span. */
export const lanesOf = ({
  count,
  at,
}: Borders.Strokes): Record<direction.Direction, Lanes> => {
  const lanes = (dir: direction.Direction, across: number, along: number): Lanes =>
    Array.from({ length: across + 1 }, (_, index) =>
      Array.from({ length: along }, (_, span) => at(dir, index, span)),
    );
  return { x: lanes("x", count.y, count.x), y: lanes("y", count.x, count.y) };
};

/** @returns how a table draws, also while a drag moves its rows (y) or columns (x). */
export const drawnOf = (
  t: table.Table,
  { x, y }: Partial<Record<direction.Direction, Move.Plan>> = {},
): UseDrawnReturn => {
  const sizes = {
    x: t.columns.map(({ size }) => size),
    y: t.rows.map(({ size }) => size),
  };
  const view = { width: 0, height: 0 };
  const place = { sizes, count: xy.ZERO, view, inset: 0 };
  const useIt = (): UseDrawnReturn =>
    useDrawn({
      ...place,
      formats: formatOf(t),
      columns: t.columns.map(({ key }) => key),
      merges: Merge.mergesOf(t),
      frozen: Frozen.construct(place),
      scrolled: { x: false, y: false },
      scroll: { subscribe: () => () => {}, get: () => xy.ZERO },
      offset: xy.ZERO,
      gridlines: true,
      indicators: true,
      radius: 0,
      movedRows: y ?? null,
      movedColumns: x ?? null,
    });
  return renderHook(useIt).result.current;
};
