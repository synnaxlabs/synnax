// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, location, type scale, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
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

export interface LayoutContext extends render.LayoutContext, RuleProps {}

/** Where a rule draws in a frame, and what it writes after the frame. */
export interface Layout {
  props: RuleProps;
  /** The pixel from the top of the plot box that the rule draws at, or NaN. */
  pixel: number;
  /** The pixel to store as `pixelPosition`, or null to keep the stored one. */
  pixelPosition: number | null;
  /** The value to store while the user drags the rule, or null to keep it. */
  dragValue: number | null;
  /** The position to propose to main, or null. */
  proposal: number | null;
  /** True when the stored value clears. */
  clearValue: boolean;
}

/** The pass that every rule draws in. */
export const PASS: render.Pass = { key: "rules", canvas: "upper2d" };
const PASSES = [PASS];

interface InternalState {
  renderCtx: render.Context;
}

const PIXEL_POS_UPDATE_DIST = 3;
const TRIANGLE_SIZE = 4;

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
export class Rule
  extends aether.Leaf<typeof ruleStateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "Rule";

  override schema = ruleStateZ;
  readonly passes = PASSES;
  private lastDrag: number | null = null;
  private valuePixel: number | null = null;
  // The last proposal. The rule draws at it until main's position moves off `from`, so
  // it does not jump back while main stores the new position.
  private pending: Pending | null = null;
  private proposals = 0;

  override afterUpdate(ctx: aether.Context): void {
    this.internal.renderCtx = render.Context.use(ctx);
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

  layout(props: LayoutContext): Layout {
    const { decimalToDataScale: scale, plot } = props;
    const height = box.height(plot);
    const { drag } = this.state;
    const empty = { props, pixelPosition: null, proposal: null, clearValue: false };
    if (drag != null) {
      const moved =
        this.valuePixel == null ||
        Math.abs(drag - this.valuePixel) >= PIXEL_POS_UPDATE_DIST;
      return {
        ...empty,
        pixel: drag,
        pixelPosition: this.settle(drag).pixelPosition,
        dragValue: moved ? scale.pos(drag / height) : null,
      };
    }
    let proposal: number | null = null;
    if (this.lastDrag != null) proposal = scale.pos(this.lastDrag / height);
    else if (this.state.position == null && this.pending == null)
      proposal = scale.pos(0.5);
    const pending = proposal ?? this.pending?.position ?? null;
    const position = pending ?? this.state.position;
    const clearValue = pending == null && this.state.value != null;
    const settled =
      position == null
        ? { pixel: NaN, pixelPosition: null }
        : this.settle(scale.reverse().pos(position) * height);
    return { ...empty, ...settled, dragValue: null, proposal, clearValue };
  }

  // settle returns the pixel to draw at: the stored pixel when pixel is less than one
  // pixel from it.
  private settle(pixel: number): Pick<Layout, "pixel" | "pixelPosition"> {
    const prev = this.state.pixelPosition;
    if (isNaN(pixel) || (prev != null && Math.abs(pixel - prev) < 1))
      return { pixel: isNaN(pixel) ? pixel : (prev ?? pixel), pixelPosition: null };
    return { pixel, pixelPosition: pixel };
  }

  draw({ props, pixel }: Layout): void {
    const { location: l, plot, container } = props;
    const { upper2d: canvas } = this.internal.renderCtx;
    const scissor = box.construct(
      box.left(container),
      box.top(plot),
      box.width(container),
      box.height(plot),
    );
    const clearScissor = this.internal.renderCtx.scissor(scissor, xy.ZERO, ["upper2d"]);
    // The position for the main thread is relative to the plot box, so offset it to the
    // canvas.
    const pos = pixel + box.top(plot);
    try {
      canvas.rule({
        stroke: this.state.color,
        lineWidth: this.state.lineWidth,
        lineDash: this.state.lineDash,
        direction: location.direction(l),
        region: plot,
        position: pos,
      });
      canvas.fillStyle = color.hex(this.state.color);
      canvas.lineJoin = "round";
      canvas.lineWidth = 3.5;
      canvas.lineCap = "round";
      canvas.beginPath();
      if (l === "left") {
        const arrowPos = box.left(plot) - 1;
        canvas.moveTo(arrowPos, pos);
        canvas.lineTo(arrowPos - TRIANGLE_SIZE, pos - TRIANGLE_SIZE);
        canvas.lineTo(arrowPos - TRIANGLE_SIZE, pos + TRIANGLE_SIZE);
      } else if (l === "right") {
        canvas.moveTo(box.right(plot), pos);
        canvas.lineTo(box.right(plot) + TRIANGLE_SIZE, pos - TRIANGLE_SIZE);
        canvas.lineTo(box.right(plot) + TRIANGLE_SIZE, pos + TRIANGLE_SIZE);
      }
      canvas.closePath();
      canvas.stroke();
    } finally {
      clearScissor();
    }
  }

  afterDraw({ pixelPosition, dragValue, proposal, clearValue }: Layout): void {
    if (this.state.drag != null) {
      if (dragValue != null) {
        this.valuePixel = this.state.drag;
        this.setState((p) => ({ ...p, value: dragValue }));
      }
    } else {
      if (proposal != null) this.propose(proposal);
      this.lastDrag = null;
      this.valuePixel = null;
      if (clearValue) this.setState((p) => ({ ...p, value: null }));
    }
    if (pixelPosition != null) this.setState((p) => ({ ...p, pixelPosition }));
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [Rule.TYPE]: Rule,
};
