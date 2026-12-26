// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, scale, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import type { draw2d } from "@/vis/draw2d";
import { render } from "@/vis/render";

const laneZ = z.object({ key: z.string(), size: z.number() });

export const tableStateZ = z.object({
  region: box.box,
  /** The columns and rows in order, with their sizes in px. */
  columns: laneZ.array().default([]),
  rows: laneZ.array().default([]),
  /** Where the first cell starts in the region before the table scrolls. */
  offset: xy.xyZ.default(xy.ZERO),
  scroll: xy.xyZ.default(xy.ZERO),
  clearOverScan: xy.crudeZ.default(0),
  visible: z.boolean().default(true),
  /** Keys of cells that draw nothing, such as the ones a row or column move slides. */
  hidden: z.array(z.string()).default([]),
});

/** What the table gives each cell to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the table's own coordinates to canvas pixels. */
  viewportScale: scale.XY;
}

type Element = render.KeyedElement<LayoutContext, render.BoxedLayout | null> & {
  /** The text style that the draw of the element sets, if it sets one. */
  textStyle?: () => draw2d.TextStyle;
};

const isElement = render.isElement<
  LayoutContext,
  aether.Component,
  render.BoxedLayout | null
>;

const isStyled = (c: aether.Component): c is aether.Component & Required<Element> =>
  "textStyle" in c && c.textStyle != null;

export const cellStateZ = z.object({
  /** The keys of the row and the column that the cell is in. */
  row: z.string(),
  column: z.string(),
});

/** Holds the elements of one cell, which lay out from the top left of the cell. */
export class Cell extends aether.Composite<typeof cellStateZ> {
  static readonly TYPE = "TableCell";
  static readonly stateZ = cellStateZ;
  override schema = Cell.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    render.request(ctx, "layout");
  }
}

// place moves an element from the top left of the table to origin.
const place = (el: Element, origin: xy.XY): Element => ({
  key: el.key,
  passes: el.passes,
  layout: (ctx) =>
    el.layout({ ...ctx, viewportScale: ctx.viewportScale.translate(origin) }),
  draw: (layout, ctx) => el.draw(layout, ctx),
  afterDraw: (layout, hit) => el.afterDraw?.(layout, hit),
});

/** Where a row or a column is along its axis, in the table's own coordinates. */
interface Span {
  start: number;
  size: number;
}

const spansOf = (lanes: z.infer<typeof laneZ>[]): Map<string, Span> => {
  let start = 0;
  return new Map(
    lanes.map(({ key, size }) => {
      const span = { start, size };
      start += size;
      return [key, span];
    }),
  );
};

interface InternalState {
  columns: Map<string, Span>;
  rows: Map<string, Span>;
  renderCtx: render.Context;
  handleError: status.ErrorHandler;
  view: render.DamageView<LayoutContext, render.BoxedLayout | null>;
}

const CANVASES: render.CanvasVariant[] = ["upper2d", "lower2d"];

const PASSES = [render.LOWER_2D, render.UPPER_2D];

export class Table extends aether.Composite<typeof tableStateZ, InternalState, Cell> {
  static readonly TYPE = "Table";
  static readonly stateZ = tableStateZ;
  override schema = Table.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state } = this;
    i.columns = spansOf(state.columns);
    i.rows = spansOf(state.rows);
    i.renderCtx = render.Context.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.view ??= new render.DamageView(ctx, {
      key: `${Table.TYPE}-${this.key}`,
      passes: PASSES,
      canvases: CANVASES,
      elements: () => this.elements,
      layoutContext: () => this.layoutContext,
      render: (d) => this.render(d),
    });
    i.view.update(ctx, state);
  }

  override afterDelete(): void {
    this.internal.view.delete();
  }

  /** Where the first cell is, from the top left of the region. */
  private get origin(): xy.XY {
    return xy.sub(this.state.offset, this.state.scroll);
  }

  private get layoutContext(): LayoutContext {
    return {
      region: this.state.region,
      canvases: CANVASES,
      pointer: null,
      viewportScale: scale.XY.translate(
        xy.translate(box.topLeft(this.state.region), this.origin),
      ),
    };
  }

  // A cell off screen gives no elements, so it measures no text.
  private get elements(): Element[] {
    const { columns, rows } = this.internal;
    const visible = box.construct(
      xy.scale(this.origin, -1),
      box.dims(this.state.region),
    );
    const hidden = new Set(this.state.hidden);
    return this.children.flatMap((cell) => {
      const column = columns.get(cell.state.column);
      const row = rows.get(cell.state.row);
      if (column == null || row == null || hidden.has(cell.key)) return [];
      const origin = { x: column.start, y: row.start };
      const area = box.construct(origin, { width: column.size, height: row.size });
      if (box.areaIsZero(box.intersection(area, visible))) return [];
      return cell.children.filter(isElement).map((el) => place(el, origin));
    });
  }

  /** The text style of the first element that sets one. */
  private get textStyle(): draw2d.TextStyle | undefined {
    for (const cell of this.children) {
      const styled = cell.children.find(isStyled);
      if (styled != null) return styled.textStyle();
    }
    return undefined;
  }

  /** Draws each element that meets damage, by default the region of the table. */
  render(damage: readonly box.Box[] = [box.construct(this.state.region)]): void {
    if (this.deleted || !this.state.visible) return;
    const { renderCtx, view, handleError } = this.internal;
    // Each cell draws inside a save of its own, and the canvas keeps its style cache
    // across a save. So when the cells share a text style, a cell writes none of it.
    const canvas = renderCtx.upper2d;
    canvas.save();
    try {
      const style = this.textStyle;
      if (style != null) {
        canvas.font = style.font;
        canvas.textAlign = style.textAlign;
        canvas.textBaseline = style.textBaseline;
        canvas.fillStyle = style.fillStyle;
      }
      const errors = view.draw(damage);
      if (errors.length > 0) handleError(errors[0], "Failed to render table");
    } finally {
      canvas.restore();
    }
  }
}

export const REGISTRY = {
  [Table.TYPE]: Table,
  [Cell.TYPE]: Cell,
};
