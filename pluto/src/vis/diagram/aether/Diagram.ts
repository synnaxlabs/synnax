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

export const diagramStateZ = z.object({
  position: xy.xyZ,
  zoom: z.number(),
  region: box.box,
  clearOverScan: xy.crudeZ.default(5),
  visible: z.boolean().default(true),
});

/** What the diagram gives each element to lay out. */
interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the diagram to canvas pixels. */
  viewportScale: scale.XY;
}

interface InternalState {
  renderCtx: render.Context;
  viewportScale: scale.XY;
  handleError: status.ErrorHandler;
  stopListeningRestore?: destructor.Destructor;
}

const CANVASES: render.CanvasVariant[] = ["upper2d", "lower2d"];

const PASSES = [render.LOWER_2D, render.UPPER_2D];

export class Diagram extends aether.Composite<typeof diagramStateZ, InternalState> {
  static readonly TYPE = "Diagram";
  static readonly stateZ = diagramStateZ;
  override schema = Diagram.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.renderCtx = render.Context.use(ctx);
    i.handleError = status.useErrorHandler(ctx);
    i.stopListeningRestore?.();
    i.stopListeningRestore = i.renderCtx.on2DRestore(() => {
      if (this.state.visible) this.requestRender("high");
    });
    render.control(ctx, () => {
      if (!this.state.visible) return;
      this.requestRender("low");
    });
    if (!this.state.visible && !this.prevState.visible) return;
    i.viewportScale = scale.XY.magnify(xy.construct(this.state.zoom))
      .translate(box.topLeft(this.state.region))
      .translate(this.state.position);
    this.requestRender("high");
  }

  override afterDelete(): void {
    this.internal.stopListeningRestore?.();
    this.requestRender("high");
  }

  render(): render.Cleanup | undefined {
    if (this.deleted) return undefined;
    const { renderCtx, handleError, viewportScale } = this.internal;
    const region = box.construct(this.state.region);
    if (!this.state.visible)
      return () => renderCtx.erase(region, this.state.clearOverScan, ...CANVASES);
    const clearScissor = renderCtx.scissor(region, xy.ZERO, CANVASES);
    try {
      const ctx: LayoutContext = {
        region,
        canvases: CANVASES,
        pointer: null,
        viewportScale,
      };
      const elements = this.children.filter(
        render.isElement<LayoutContext, aether.Component>,
      );
      const errors = render.drawElements(PASSES, elements, ctx);
      if (errors.length > 0) handleError(errors[0], "Failed to render diagram");
    } finally {
      clearScissor();
    }
    const eraseRegion = box.copy(this.state.region);
    return () => {
      renderCtx.lower2d.fillStyle = "#000000";
      renderCtx.lower2d.fillRect(
        ...xy.couple(box.topLeft(eraseRegion)),
        box.width(eraseRegion),
        box.height(eraseRegion),
      );
      renderCtx.erase(eraseRegion, this.state.clearOverScan, ...CANVASES);
    };
  }

  private requestRender(priority: render.Priority): void {
    const { renderCtx } = this.internal;
    renderCtx.loop.set({
      key: `${Diagram.TYPE}-${this.key}`,
      render: this.render.bind(this),
      priority,
      canvases: CANVASES,
    });
  }
}

export const REGISTRY = {
  [Diagram.TYPE]: Diagram,
};
