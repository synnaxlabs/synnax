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

const sizedZ = z.object({ key: z.string(), size: z.number() });

export const tableStateZ = z.object({
  region: box.box,
  /** The columns and rows in order, with their sizes in px. */
  columns: sizedZ.array().default([]),
  rows: sizedZ.array().default([]),
  /** Where the first cell starts in the region before the table scrolls. */
  offset: xy.xyZ.default(xy.ZERO),
  scroll: xy.xyZ.default(xy.ZERO),
  clearOverScan: xy.crudeZ.default(0),
  visible: z.boolean().default(true),
  /** Keys of cells that draw nothing, such as the ones a row or column move slides. */
  hidden: z.array(z.string()).default([]),
});

/** What a cell gives each of its parts to lay out. */
interface PartLayoutContext extends render.LayoutContext {
  viewportScale: scale.XY;
}

/** What the table gives each cell to lay out. */
interface CellLayoutContext extends render.LayoutContext {
  /** @returns where a cell is on the canvas, or null for a cell that does not show. */
  areaOf: (cell: Cell) => box.Box | null;
}

type Part = render.Element<PartLayoutContext, render.BoxedLayout | null, unknown> & {
  /** The text style that the draw of the part sets, if it sets one. */
  textStyle?: () => draw2d.TextStyle;
  /** Starts the stream that the part reports on, as its first layout does. */
  start?: () => void;
};

const isPart = render.isElement<
  PartLayoutContext,
  aether.Component,
  render.BoxedLayout | null
>;

interface CellLayout extends render.BoxedLayout {
  parts: { part: Part; layout: render.BoxedLayout }[];
}

const CANVASES: render.CanvasVariant[] = ["upper2d"];

const PASSES = [render.UPPER_2D];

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
  readonly passes = PASSES;

  override afterUpdate(ctx: aether.Context): void {
    this.internal.renderCtx = render.Context.use(ctx);
    const request = render.useRequestor(ctx, this.key);
    render.control(ctx, request);
    request("layout");
  }

  private get parts(): Part[] {
    return this.children.filter(isPart);
  }

  /** The text style of the first part that sets one. */
  get textStyle(): draw2d.TextStyle | undefined {
    return this.parts.find((part) => part.textStyle != null)?.textStyle?.();
  }

  layout(ctx: CellLayoutContext): CellLayout | null {
    const area = ctx.areaOf(this);
    if (area == null) {
      // With no stream, a cell out of view would report that its data is missing.
      this.parts.forEach((part) => part.start?.());
      return null;
    }
    const { region, canvases, pointer } = ctx;
    const viewportScale = scale.XY.translate(box.topLeft(area));
    const parts = this.parts.flatMap((part) => {
      const layout = part.layout({ region, canvases, pointer, viewportScale });
      return layout == null ? [] : [{ part, layout }];
    });
    if (parts.length === 0) return null;
    return { parts, box: box.bound(parts.map(({ layout }) => layout.box)) };
  }

  draw(layout: CellLayout | null, ctx: render.DrawContext<unknown>): void {
    const canvas = this.internal.renderCtx.upper2d;
    layout?.parts.forEach(({ part, layout }) => {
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

const spansOf = (items: z.infer<typeof sizedZ>[]): Map<string, Span> => {
  let start = 0;
  return new Map(
    items.map(({ key, size }) => {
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

  private get layoutContext(): CellLayoutContext {
    const { columns, rows, hidden } = this.internal;
    const { region, offset, scroll } = this.state;
    const origin = xy.translate(box.topLeft(region), xy.sub(offset, scroll));
    return {
      region,
      canvases: CANVASES,
      pointer: null,
      areaOf: (cell) => {
        const column = columns.get(cell.state.column);
        const row = rows.get(cell.state.row);
        if (column == null || row == null || hidden.has(cell.key)) return null;
        const area = box.construct(
          { x: origin.x + column.start, y: origin.y + row.start },
          { width: column.size, height: row.size },
        );
        // A cell off screen measures no text.
        return box.areaIsZero(box.intersection(area, region)) ? null : area;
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
