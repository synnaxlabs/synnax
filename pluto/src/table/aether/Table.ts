// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type destructor, scale, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { status } from "@/status/aether";
import { render } from "@/vis/render";

export const tableStateZ = z.object({
  region: box.box,
  scroll: xy.xyZ.default(xy.ZERO),
  clearOverScan: xy.crudeZ.default(0),
  visible: z.boolean().default(true),
  /** Keys of cells that draw nothing, such as the ones a row or column move slides. */
  hidden: z.array(z.string()).default([]),
});

/** What the table gives each cell to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the table's unscrolled coordinates to canvas pixels. */
  viewportScale: scale.XY;
}

// A cell lays out only while its box, in the table's unscrolled coordinates, meets the
// visible part of the table, so a cell off screen measures no text.
type Cell = render.Element<LayoutContext, unknown, unknown> & { readonly box: box.Box };

const isCell = (c: aether.Component): c is aether.Component & Cell =>
  render.isElement<LayoutContext, aether.Component>(c) && "box" in c;

interface InternalState {
  renderCtx: render.Context;
  handleError: status.ErrorHandler;
  stopListeningRestore?: destructor.Destructor;
}

const CANVASES: render.CanvasVariant[] = ["upper2d", "lower2d"];

const PASSES = [render.LOWER_2D, render.UPPER_2D];

export class Table extends aether.Composite<typeof tableStateZ, InternalState> {
  static readonly TYPE = "Table";
  static readonly stateZ = tableStateZ;
  override schema = Table.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.renderCtx = render.Context.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.stopListeningRestore?.();
    i.stopListeningRestore = i.renderCtx.on2DRestore(() => {
      if (this.state.visible) this.requestRender("layout");
    });
    render.control(ctx, (reason, priority) => {
      if (!this.state.visible) return;
      this.requestRender(reason, priority);
    });
    if (!this.state.visible) {
      i.renderCtx.loop.remove(this.renderKey);
      return;
    }
    this.requestRender("layout");
  }

  override afterDelete(): void {
    this.internal.stopListeningRestore?.();
    this.internal.renderCtx.loop.remove(this.renderKey);
  }

  private get renderKey(): string {
    return `${Table.TYPE}-${this.key}`;
  }

  render(): void {
    if (this.deleted || !this.state.visible) return;
    const { renderCtx, handleError } = this.internal;
    const viewportScale = scale.XY.translate(
      xy.sub(box.topLeft(this.state.region), this.state.scroll),
    );
    const clearScissor = renderCtx.scissor(
      this.state.region,
      xy.construct(this.state.clearOverScan),
      CANVASES,
    );

    const visible = box.construct(this.state.scroll, box.dims(this.state.region));
    const hidden = new Set(this.state.hidden);
    const shown = (c: aether.Component): c is aether.Component & Cell =>
      isCell(c) &&
      !hidden.has(c.key) &&
      !box.areaIsZero(box.intersection(c.box, visible));
    try {
      const ctx: LayoutContext = {
        region: this.state.region,
        canvases: CANVASES,
        pointer: null,
        viewportScale,
      };
      const errors = render.drawElements(
        PASSES,
        this.children.filter(shown),
        ctx,
        renderCtx,
      );
      if (errors.length > 0) handleError(errors[0], "Failed to render table");
    } finally {
      clearScissor();
    }
  }

  private requestRender(
    reason: render.RenderReason,
    priority: render.Priority = render.priorityOf(reason),
  ): void {
    const { renderCtx } = this.internal;
    renderCtx.loop.set({
      key: this.renderKey,
      render: this.render.bind(this),
      priority,
      canvases: CANVASES,
      region: box.construct(this.state.region),
      overscan: xy.construct(this.state.clearOverScan),
      reason,
    });
  }
}

export const REGISTRY = {
  [Table.TYPE]: Table,
};
