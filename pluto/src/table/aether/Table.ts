// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, dimensions, type direction, scale, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import { Reads } from "@/table/aether/Reads";
import { Watch } from "@/table/aether/Watch";
import type { draw2d } from "@/vis/draw2d";
import { render } from "@/vis/render";

const sizedZ = z.object({ key: z.string(), size: z.number() });

export const tableStateZ = z.object({
  /** The size of the container with its scroll bars. Only the page reads it. */
  container: dimensions.dimensionsZ.default(dimensions.ZERO),
  /** The part of the container that its scroll bars leave, where the cells show. */
  region: box.box,
  /** The columns and rows in order, with their sizes in px. */
  columns: sizedZ.array().default([]),
  rows: sizedZ.array().default([]),
  /** Where the first cell starts in the region before the table scrolls. */
  offset: xy.xyZ.default(xy.ZERO),
  scroll: xy.xyZ.default(xy.ZERO),
  /** The size of the strips with the letters and the numbers, which stay in view. */
  inset: z.number().default(0),
  /** The size of the first columns (x) and rows (y) that stay in view, in px. */
  frozen: xy.xyZ.default(xy.ZERO),
  clearOverScan: xy.crudeZ.default(0),
  visible: z.boolean().default(true),
  /** Keys of cells that draw nothing, such as the ones a row or column move slides. */
  hidden: z.array(z.string()).default([]),
});

/** What a cell gives each of its parts to lay out. */
interface PartLayoutContext extends render.LayoutContext {
  viewportScale: scale.XY;
}

/** Where a cell is on the canvas. */
interface Area {
  box: box.Box;
  /** The part of the cell that shows, when the parts that stay in view cover some. */
  clip?: box.Box;
}

/** What the table gives each cell to lay out. */
interface CellLayoutContext extends render.LayoutContext {
  /** @returns where a cell is on the canvas, or null for a cell that does not show. */
  areaOf: (cell: Cell) => Area | null;
}

type Part = render.Element<PartLayoutContext, render.BoxedLayout | null, unknown> & {
  /** The text style that the draw of the part sets, if it sets one. */
  textStyle?: () => draw2d.TextStyle;
  /** Starts the stream that the part reports on, as its first layout does. */
  start?: () => void;
  /** The value that the part draws, as text, or null while it loads. */
  text?: string | null;
};

const isPart = render.isElement<
  PartLayoutContext,
  aether.Component,
  render.BoxedLayout | null
>;

interface CellLayout extends render.BoxedLayout, Pick<Area, "clip"> {
  parts: { part: Part; layout: render.BoxedLayout }[];
}

const CANVASES: render.CanvasVariant[] = ["upper2d"];

const PASSES = [render.UPPER_2D];

export const cellStateZ = z.object({
  /** The keys of the row and the column that the cell is in. */
  row: z.string(),
  column: z.string(),
  /** The keys of the last row and column of a merged cell. */
  lastRow: z.string().optional(),
  lastColumn: z.string().optional(),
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

  /**
   * The value that the cell draws, an empty string when it draws none, or null while it
   * loads.
   */
  get text(): string | null {
    for (const { text } of this.parts) if (text !== undefined) return text;
    return "";
  }

  layout(ctx: CellLayoutContext): CellLayout | null {
    const area = ctx.areaOf(this);
    if (area == null) {
      // With no stream, a cell out of view would report that its data is missing.
      this.parts.forEach((part) => part.start?.());
      return null;
    }
    const { region, canvases, pointer } = ctx;
    const { clip } = area;
    const viewportScale = scale.XY.translate(box.topLeft(area.box));
    const parts = this.parts.flatMap((part) => {
      const layout = part.layout({ region, canvases, pointer, viewportScale });
      return layout == null ? [] : [{ part, layout }];
    });
    if (parts.length === 0) return null;
    const bound = box.bound(parts.map(({ layout }) => layout.box));
    if (clip == null) return { parts, box: bound };
    // Each redraw of the box draws every cell that meets it, so it ends at the clip.
    const shown = box.intersection(bound, clip);
    return box.areaIsZero(shown) ? null : { parts, box: shown, clip };
  }

  draw(layout: CellLayout | null, ctx: render.DrawContext<unknown>): void {
    if (layout == null) return;
    const canvas = this.internal.renderCtx.upper2d;
    const release = layout.clip == null ? undefined : canvas.scissor(layout.clip);
    try {
      layout.parts.forEach(({ part, layout }) => {
        canvas.save();
        part.draw(layout, ctx);
        canvas.restore();
      });
    } finally {
      release?.();
    }
  }

  afterDraw(layout: CellLayout | null): void {
    layout?.parts.forEach(({ part, layout }) => part.afterDraw?.(layout, null));
  }
}

export const tableMethodsZ = {
  /**
   * Returns the value that each of the cells draws, by the key of the cell. A cell that
   * draws none is absent, and one that still loads is null.
   */
  texts: z.function({
    input: z.tuple([z.array(z.string())]),
    output: z.record(z.string(), z.string().nullable()),
  }),
};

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

export class Table
  extends aether.Composite<
    typeof tableStateZ,
    InternalState,
    Cell,
    typeof tableMethodsZ
  >
  implements aether.HandlersFromSchema<typeof tableMethodsZ>
{
  static readonly TYPE = "Table";
  static readonly stateZ = tableStateZ;
  static readonly methodsZ = tableMethodsZ;
  override schema = Table.stateZ;
  override methods = Table.methodsZ;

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
    const { region, offset, scroll, inset, frozen } = this.state;
    const corner = box.topLeft(region);
    const origin = xy.translate(corner, xy.sub(offset, scroll));
    // What stays in view scrolls until it meets the strips, as a sticky element does.
    const held = {
      x: Math.max(origin.x, corner.x + inset),
      y: Math.max(origin.y, corner.y + inset),
    };
    // Where a row or a column is on the canvas, and where what covers it ends.
    const place = (dir: direction.Direction, { start }: Span) =>
      start < frozen[dir]
        ? { start: held[dir] + start, edge: held[dir] }
        : { start: origin[dir] + start, edge: held[dir] + frozen[dir] };
    // A merged cell that starts in what stays in view never ends before it.
    const endOf = (dir: direction.Direction, last: Span): number => {
      const { start, edge } = place(dir, last);
      return Math.max(start + last.size, edge);
    };
    return {
      region,
      canvases: CANVASES,
      pointer: null,
      areaOf: (cell) => {
        const { state } = cell;
        const column = columns.get(state.column);
        const row = rows.get(state.row);
        const lastColumn = columns.get(state.lastColumn ?? state.column);
        const lastRow = rows.get(state.lastRow ?? state.row);
        if (column == null || row == null || lastColumn == null || lastRow == null)
          return null;
        if (hidden.has(cell.key)) return null;
        const x = place("x", column);
        const y = place("y", row);
        const area = box.construct(
          { x: x.start, y: y.start },
          { x: endOf("x", lastColumn), y: endOf("y", lastRow) },
        );
        const isCut = x.start < x.edge || y.start < y.edge;
        const shown = isCut
          ? box.construct({ x: x.edge, y: y.edge }, box.bottomRight(region))
          : region;
        const clip = box.intersection(area, shown);
        // A cell off screen measures no text.
        if (box.areaIsZero(clip)) return null;
        return isCut ? { box: area, clip } : { box: area };
      },
    };
  }

  texts(cells: string[]): Record<string, string | null> {
    const keys = new Set(cells);
    const texts: Record<string, string | null> = {};
    for (const cell of this.children) {
      if (!keys.has(cell.key)) continue;
      const { text } = cell;
      if (text !== "") texts[cell.key] = text;
    }
    return texts;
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

export { Reads, Watch };

export const REGISTRY = {
  [Table.TYPE]: Table,
  [Cell.TYPE]: Cell,
  [Reads.TYPE]: Reads,
  [Watch.TYPE]: Watch,
};
