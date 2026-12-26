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

export const tableStateZ = z.object({
  region: box.box,
  /** Where the table starts in the region before it scrolls. */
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

// A cell lays out only while its box, in the table's own coordinates, meets the
// visible part of the table, so a cell off screen measures no text.
type Cell = render.KeyedElement<LayoutContext, render.BoxedLayout | null> & {
  readonly box: box.Box;
  /** The text style the cell's draw sets, if it sets one. */
  textStyle?: () => draw2d.TextStyle;
};

const isCell = (c: aether.Component): c is aether.Component & Cell =>
  render.isElement<LayoutContext, aether.Component, render.BoxedLayout | null>(c) &&
  "box" in c;

const isStyled = (
  c: aether.Component,
): c is aether.Component & Required<Pick<Cell, "textStyle">> =>
  isCell(c) && c.textStyle != null;

interface InternalState {
  renderCtx: render.Context;
  handleError: status.ErrorHandler;
  view: render.DamageView<LayoutContext, render.BoxedLayout | null>;
}

const CANVASES: render.CanvasVariant[] = ["upper2d", "lower2d"];

const PASSES = [render.LOWER_2D, render.UPPER_2D];

export class Table extends aether.Composite<typeof tableStateZ, InternalState> {
  static readonly TYPE = "Table";
  static readonly stateZ = tableStateZ;
  override schema = Table.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state } = this;
    i.renderCtx = render.Context.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.view ??= new render.DamageView(ctx, {
      key: `${Table.TYPE}-${this.key}`,
      passes: PASSES,
      canvases: CANVASES,
      elements: () => this.cells,
      layoutContext: () => this.layoutContext,
      render: (d) => this.render(d),
    });
    i.view.update(ctx, state);
  }

  override afterDelete(): void {
    this.internal.view.delete();
  }

  /** Where the top left of the table is, from the top left of the region. */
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

  private get cells(): Cell[] {
    const visible = box.construct(
      xy.scale(this.origin, -1),
      box.dims(this.state.region),
    );
    const hidden = new Set(this.state.hidden);
    const shown = (c: aether.Component): c is aether.Component & Cell =>
      isCell(c) &&
      !hidden.has(c.key) &&
      !box.areaIsZero(box.intersection(c.box, visible));
    return this.children.filter(shown);
  }

  /** Draws each shown cell that meets damage, by default the region of the table. */
  render(damage: readonly box.Box[] = [box.construct(this.state.region)]): void {
    if (this.deleted || !this.state.visible) return;
    const { renderCtx, view, handleError } = this.internal;
    // Each cell draws inside a save of its own, and the canvas keeps its style cache
    // across a save. So when the cells share a text style, a cell writes none of it.
    const canvas = renderCtx.upper2d;
    canvas.save();
    try {
      const style = this.children.find(isStyled)?.textStyle();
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
};
