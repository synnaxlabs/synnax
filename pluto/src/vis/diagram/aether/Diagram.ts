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

type Element = render.KeyedElement<LayoutContext, render.BoxedLayout | null>;

interface InternalState {
  renderCtx: render.Context;
  viewportScale: scale.XY;
  handleError: status.ErrorHandler;
  stopListeningRestore?: destructor.Destructor;
  damage: render.Damage<LayoutContext, render.BoxedLayout | null>;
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
    // The zoom, the position, or the region can change, which moves every element.
    i.damage ??= new render.Damage();
    i.damage.mark();
    i.stopListeningRestore?.();
    i.stopListeningRestore = i.renderCtx.on2DRestore(() => {
      i.damage.mark();
      if (this.state.visible) this.requestRender("layout");
    });
    render.control(ctx, (reason, priority, key) => {
      i.damage.mark(key);
      if (!this.state.visible) return;
      this.requestRender(reason, priority);
    });
    if (!this.state.visible) {
      i.renderCtx.loop.remove(this.renderKey);
      return;
    }
    i.viewportScale = scale.XY.magnify(xy.construct(this.state.zoom))
      .translate(box.topLeft(this.state.region))
      .translate(this.state.position);
    this.requestRender("layout");
  }

  override afterDelete(): void {
    this.internal.stopListeningRestore?.();
    this.internal.renderCtx.loop.remove(this.renderKey);
  }

  private get renderKey(): string {
    return `${Diagram.TYPE}-${this.key}`;
  }

  private get layoutContext(): LayoutContext {
    return {
      region: box.construct(this.state.region),
      canvases: CANVASES,
      pointer: null,
      viewportScale: this.internal.viewportScale,
    };
  }

  private get elements(): Element[] {
    return this.children.filter(
      render.isElement<LayoutContext, aether.Component, render.BoxedLayout | null>,
    );
  }

  /** Draws each element that meets damage, by default the region of the diagram. */
  render(damage: readonly box.Box[] = [box.construct(this.state.region)]): void {
    if (this.deleted || !this.state.visible) return;
    const { renderCtx, handleError } = this.internal;
    const errors = this.internal.damage.draw(
      PASSES,
      this.elements,
      this.layoutContext,
      damage,
      renderCtx,
    );
    if (errors.length > 0) handleError(errors[0], "Failed to render diagram");
  }

  private requestRender(
    reason: render.RenderReason,
    priority: render.Priority = render.priorityOf(reason),
  ): void {
    const { renderCtx, damage } = this.internal;
    renderCtx.loop.set({
      key: this.renderKey,
      render: (d) => this.render(d),
      priority,
      canvases: CANVASES,
      region: box.construct(this.state.region),
      overscan: xy.construct(this.state.clearOverScan),
      damage: () => damage.collect(this.elements, this.layoutContext, renderCtx.dpr),
      reason,
    });
  }
}

export const REGISTRY = {
  [Diagram.TYPE]: Diagram,
};
