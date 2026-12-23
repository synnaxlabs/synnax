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
import { Grid } from "@/vis/diagram/aether/grid";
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
  viewportScale: scale.XY;
  handleError: status.ErrorHandler;
  view: render.DamageView<LayoutContext, render.BoxedLayout | null>;
}

const CANVASES: render.CanvasVariant[] = ["upper2d", "lower2d"];

const PASSES = [render.BACK_2D, render.LOWER_2D, render.UPPER_2D];

export class Diagram extends aether.Composite<typeof diagramStateZ, InternalState> {
  static readonly TYPE = "Diagram";
  static readonly stateZ = diagramStateZ;
  override schema = Diagram.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i, state } = this;
    i.handleError = status.useErrorHandler(ctx);
    if (state.visible)
      i.viewportScale = scale.XY.magnify(xy.construct(state.zoom))
        .translate(box.topLeft(state.region))
        .translate(state.position);
    i.view ??= new render.DamageView(ctx, {
      key: `${Diagram.TYPE}-${this.key}`,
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

  private get layoutContext(): LayoutContext {
    return {
      region: box.construct(this.state.region),
      canvases: CANVASES,
      pointer: null,
      viewportScale: this.internal.viewportScale,
    };
  }

  private get elements(): Element[] {
    const elements = this.children.filter(
      render.isElement<LayoutContext, aether.Component, render.BoxedLayout | null>,
    );
    if (elements.every(({ order }) => order == null || order === 0)) return elements;
    return elements.sort((a, b) => (a.order ?? 0) - (b.order ?? 0));
  }

  /** Draws each element that meets damage, by default the region of the diagram. */
  render(damage: readonly box.Box[] = [box.construct(this.state.region)]): void {
    if (this.deleted || !this.state.visible) return;
    const errors = this.internal.view.draw(damage);
    if (errors.length > 0)
      this.internal.handleError(errors[0], "Failed to render diagram");
  }
}

export const REGISTRY = {
  [Diagram.TYPE]: Diagram,
  [Grid.TYPE]: Grid,
};
