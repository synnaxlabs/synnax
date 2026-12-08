// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, location, type scale } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { theming } from "@/theming/aether";
import { Draw2D } from "@/vis/draw2d";
import { render } from "@/vis/render";

export const ruleStateZ = z.object({
  position: z.number().optional(),
  drag: z.number().nullable().default(null),
  pixelPosition: z.number().optional(),
  value: z.number().nullable().default(null),
  proposal: z
    .object({ key: z.number(), position: z.number() })
    .nullable()
    .default(null),
  lineWidth: z.number().default(1),
  lineDash: z.number().default(20),
  color: color.colorZ,
});

export interface RuleProps {
  location: location.Location;
  decimalToDataScale: scale.Transform;
  plot: box.Box;
  container: box.Box;
}

interface InternalState {
  renderCtx: render.Context;
  draw: Draw2D;
}

const PIXEL_POS_UPDATE_DIST = 3;

interface Pending {
  position: number;
  from: number | undefined;
}

/**
 * A horizontal line across the plot at a data value. Main writes `position`, the
 * style, and `drag`, the pixel offset in the plot box while the user drags the rule.
 * The worker writes `pixelPosition` and `value`, where it draws, and `proposal`, the
 * position main should store: at the end of a drag, and the middle when `position` is
 * null.
 */
export class Rule extends aether.Leaf<typeof ruleStateZ, InternalState> {
  static readonly TYPE = "Rule";

  override schema = ruleStateZ;
  private lastDrag: number | null = null;
  private valuePixel: number | null = null;
  // The last proposal. The rule draws at it until main's position moves off `from`, so
  // it does not jump back while main stores the new position.
  private pending: Pending | null = null;
  private proposals = 0;

  override afterUpdate(ctx: aether.Context): void {
    this.internal.renderCtx = render.Context.use(ctx);
    const theme = theming.use(ctx);
    this.internal.draw = new Draw2D(this.internal.renderCtx.upper2d, theme);
    // Main can send several drag offsets and the end of the drag in one batch, before
    // the next render, so the last offset is kept here.
    const { drag, position } = this.state;
    if (drag != null) this.lastDrag = drag;
    if (this.pending != null && position !== this.pending.from) this.pending = null;
    render.request(ctx, "tool");
  }

  override afterDelete(ctx: aether.Context): void {
    render.request(ctx, "tool");
  }

  private propose(position: number): void {
    this.pending = { position, from: this.state.position };
    this.proposals++;
    const proposal = { key: this.proposals, position };
    this.setState((p) => ({ ...p, value: position, proposal }));
  }

  private updatePositions({ decimalToDataScale: scale, plot }: RuleProps): number {
    const height = box.height(plot);
    const { drag } = this.state;
    if (drag != null) {
      if (
        this.valuePixel == null ||
        Math.abs(drag - this.valuePixel) >= PIXEL_POS_UPDATE_DIST
      ) {
        this.valuePixel = drag;
        const value = scale.pos(drag / height);
        this.setState((p) => ({ ...p, value }));
      }
      this.setPixelPosition(drag);
      return drag;
    }
    if (this.lastDrag != null) this.propose(scale.pos(this.lastDrag / height));
    else if (this.state.position == null && this.pending == null)
      this.propose(scale.pos(0.5));
    this.lastDrag = null;
    this.valuePixel = null;
    if (this.pending == null && this.state.value != null)
      this.setState((p) => ({ ...p, value: null }));
    const position = this.pending?.position ?? this.state.position;
    if (position == null) return NaN;
    return this.setPixelPosition(scale.reverse().pos(position) * height);
  }

  private setPixelPosition(pixel: number): number {
    if (isNaN(pixel)) return pixel;
    const prev = this.state.pixelPosition;
    if (prev != null && Math.abs(pixel - prev) < 1) return prev;
    this.setState((p) => ({ ...p, pixelPosition: pixel }));
    return pixel;
  }

  render(props: RuleProps): void {
    if (this.deleted) return;
    const { renderCtx } = this.internal;
    const { location: l, plot: plottingRegion } = props;
    const direction = location.direction(l);
    const { upper2d: canvas } = renderCtx;
    const draw = this.internal.draw;

    // The position for the main thread is relative to the plot box, so offset it to the
    // canvas.
    const pos = this.updatePositions(props) + box.top(props.plot);

    draw.rule({
      stroke: this.state.color,
      lineWidth: this.state.lineWidth,
      lineDash: this.state.lineDash,
      direction,
      region: plottingRegion,
      position: pos,
    });

    canvas.fillStyle = color.hex(this.state.color);
    canvas.lineJoin = "round";
    canvas.lineWidth = 3.5;
    canvas.lineCap = "round";
    canvas.beginPath();
    const TRIANGLE_SIZE = 4;
    if (l === "left") {
      const arrowPos = box.left(plottingRegion) - 1;
      canvas.moveTo(arrowPos, pos);
      canvas.lineTo(arrowPos - TRIANGLE_SIZE, pos - TRIANGLE_SIZE);
      canvas.lineTo(arrowPos - TRIANGLE_SIZE, pos + TRIANGLE_SIZE);
    } else if (l === "right") {
      canvas.moveTo(box.right(plottingRegion), pos);
      canvas.lineTo(box.right(plottingRegion) + TRIANGLE_SIZE, pos - TRIANGLE_SIZE);
      canvas.lineTo(box.right(plottingRegion) + TRIANGLE_SIZE, pos + TRIANGLE_SIZE);
    }
    canvas.closePath();
    canvas.stroke();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [Rule.TYPE]: Rule,
};
