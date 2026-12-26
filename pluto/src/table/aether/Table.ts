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
  viewportScale: scale.XY;
}

interface CellLayoutContext extends LayoutContext {
  /** @returns where a cell is in the table, or null for a cell that does not show. */
  areaOf: (cell: Cell) => box.Box | null;
}

type Part = render.Element<LayoutContext, render.BoxedLayout | null, unknown> & {
  /** The text style that the draw of the part sets, if it sets one. */
  textStyle?: () => draw2d.TextStyle;
};

const isPart = render.isElement<
  LayoutContext,
  aether.Component,
  render.BoxedLayout | null
>;

interface CellLayout extends render.BoxedLayout {
  parts: { part: Part; layout: render.BoxedLayout }[];
}

export const cellStateZ = z.object({
  /** The keys of the row and the column that the cell is in. */
  row: z.string(),
  column: z.string(),
});

interface CellInternalState {
  renderCtx: render.Context;
}

/**
 * Draws the content of one cell as one element. The content lays out from the top left
 * of the cell, and each frame that it asks for draws the whole cell.
 */
export class Cell
  extends aether.Composite<typeof cellStateZ, CellInternalState>
  implements render.KeyedElement<CellLayoutContext, CellLayout | null>
{
  static readonly TYPE = "TableCell";
  static readonly stateZ = cellStateZ;
  override schema = Cell.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    this.internal.renderCtx = render.Context.use(ctx);
    const request = render.useRequestor(ctx, this.key);
    render.control(ctx, (reason, priority) => request(reason, priority));
    request("layout");
  }

  private get parts(): Part[] {
    return this.children.filter(isPart);
  }

  get passes(): readonly render.Pass[] {
    const { parts } = this;
    return PASSES.filter((pass) => parts.some(({ passes }) => passes.includes(pass)));
  }

  /** The text style of the first part that sets one. */
  get textStyle(): draw2d.TextStyle | undefined {
    return this.parts.find((part) => part.textStyle != null)?.textStyle?.();
  }

  layout(ctx: CellLayoutContext): CellLayout | null {
    const area = ctx.areaOf(this);
    if (area == null) return null;
    const viewportScale = ctx.viewportScale.translate(box.topLeft(area));
    const parts = this.parts.flatMap((part) => {
      const layout = part.layout({ ...ctx, viewportScale });
      return layout == null ? [] : [{ part, layout }];
    });
    if (parts.length === 0) return null;
    return { parts, box: box.bound(parts.map(({ layout }) => layout.box)) };
  }

  draw(layout: CellLayout | null, ctx: render.DrawContext<unknown>): void {
    const { upper2d, lower2d } = this.internal.renderCtx;
    const canvas = ctx.pass.canvas === "upper2d" ? upper2d : lower2d;
    layout?.parts.forEach(({ part, layout }) => {
      if (!part.passes.includes(ctx.pass)) return;
      canvas.save();
      part.draw(layout, ctx);
      canvas.restore();
    });
  }

  afterDraw(layout: CellLayout | null): void {
    layout?.parts.forEach(({ part, layout }) => part.afterDraw?.(layout, null));
  }
}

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
  hidden: Set<string>;
  renderCtx: render.Context;
  handleError: status.ErrorHandler;
  view: render.DamageView<CellLayoutContext, CellLayout | null>;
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
    i.hidden = new Set(state.hidden);
    i.renderCtx = render.Context.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.view ??= new render.DamageView(ctx, {
      key: `${Table.TYPE}-${this.key}`,
      passes: PASSES,
      canvases: CANVASES,
      elements: () => this.children,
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

  private get layoutContext(): CellLayoutContext {
    const { origin } = this;
    const { region } = this.state;
    const visible = box.construct(xy.scale(origin, -1), box.dims(region));
    return {
      region,
      canvases: CANVASES,
      pointer: null,
      viewportScale: scale.XY.translate(xy.translate(box.topLeft(region), origin)),
      areaOf: (cell) => {
        const { columns, rows, hidden } = this.internal;
        const column = columns.get(cell.state.column);
        const row = rows.get(cell.state.row);
        if (column == null || row == null || hidden.has(cell.key)) return null;
        const area = box.construct(
          { x: column.start, y: row.start },
          { width: column.size, height: row.size },
        );
        // A cell off screen measures no text.
        return box.areaIsZero(box.intersection(area, visible)) ? null : area;
      },
    };
  }

  /** The text style of the first cell that sets one. */
  private get textStyle(): draw2d.TextStyle | undefined {
    for (const cell of this.children) {
      const { textStyle } = cell;
      if (textStyle != null) return textStyle;
    }
    return undefined;
  }

  /** Draws each cell that meets damage, by default the region of the table. */
  render(damage: readonly box.Box[] = [box.construct(this.state.region)]): void {
    if (this.deleted || !this.state.visible) return;
    const { renderCtx, view, handleError } = this.internal;
    // Each part draws inside a save of its own, and the canvas keeps its style cache
    // across a save. So when the parts share a text style, a part writes none of it.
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
