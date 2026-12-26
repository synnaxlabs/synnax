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
import { render } from "@/vis/render";
import { Value } from "@/vis/value/aether/value";

export const viewStateZ = z.object({ region: box.box });

type LayoutContext = Parameters<Value["layout"]>[0];

interface InternalState {
  handleError: status.ErrorHandler;
  view: render.DamageView<LayoutContext, ReturnType<Value["layout"]>>;
}

const CANVASES: render.CanvasVariant[] = ["upper2d"];

const PASSES = [render.UPPER_2D];

/** Draws values in a region of a canvas, outside any table or schematic. */
export class View extends aether.Composite<typeof viewStateZ, InternalState> {
  static readonly TYPE = "value-view";
  static readonly z = viewStateZ;
  override schema = View.z;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.handleError = status.useErrorHandler(ctx);
    i.view ??= new render.DamageView(ctx, {
      key: `${View.TYPE}-${this.key}`,
      passes: PASSES,
      canvases: CANVASES,
      elements: () => this.children.filter((c) => c instanceof Value),
      layoutContext: () => this.layoutContext,
      render: (d) => this.render(d),
    });
    const { region } = this.state;
    i.view.update(ctx, { region, visible: true, clearOverScan: xy.ZERO });
  }

  override afterDelete(): void {
    this.internal.view.delete();
  }

  private get layoutContext(): LayoutContext {
    const { region } = this.state;
    return {
      region,
      canvases: CANVASES,
      pointer: null,
      viewportScale: scale.XY.translate(box.topLeft(region)),
    };
  }

  /** Draws each value that meets damage, by default the whole region. */
  render(damage: readonly box.Box[] = [this.state.region]): void {
    if (this.deleted) return;
    const errors = this.internal.view.draw(damage);
    if (errors.length > 0)
      this.internal.handleError(errors[0], "Failed to render value");
  }
}
