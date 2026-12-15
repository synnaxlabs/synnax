// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, type scale, xy } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { render } from "@/vis/render";

/** shapeZ is one filled shape: each closed run of its edge, and its fill. */
const shapeZ = z.object({
  /** runs holds each closed run of the shape's edge, in pixels from the top left of
   * the box. */
  runs: z.array(z.array(xy.xyZ)),
  fill: color.colorZ,
});

export const backdropStateZ = z.object({
  /** box is where the shapes draw, in the units of the view. */
  box: box.box,
  shapes: z.array(shapeZ),
  /** order is the place of the shapes among the view's elements. A backdrop that holds
   * another takes a lower order, so it draws under the one it holds. */
  order: z.number().default(0),
});

interface LayoutContext extends render.LayoutContext {
  /** Maps the coordinates of the view to canvas pixels. */
  viewportScale: scale.XY;
}

interface Layout extends render.BoxedLayout {
  transform: scale.XY;
}

interface InternalState {
  render: render.Context;
  requestRender: render.Requestor;
  /** bounds holds the box and every point of the shapes, in the units of the view. */
  bounds: box.Box;
}

/** boundsOf returns the box that holds state's box and every point of its shapes. */
const boundsOf = ({ box: b, shapes }: z.infer<typeof backdropStateZ>): box.Box => {
  const { x, y } = box.topLeft(b);
  let [left, top, right, bottom] = [
    box.left(b),
    box.top(b),
    box.right(b),
    box.bottom(b),
  ];
  for (const { runs } of shapes)
    for (const run of runs)
      for (const p of run) {
        left = Math.min(left, x + p.x);
        right = Math.max(right, x + p.x);
        top = Math.min(top, y + p.y);
        bottom = Math.max(bottom, y + p.y);
      }
  return box.construct(left, top, right - left, bottom - top);
};

const PASSES = [render.BACK_2D];

/**
 * Backdrop fills shapes on the lower canvas, under the fills that the view's other
 * elements draw there, such as the level of a tank. A DOM drawing whose fills would
 * cover those draws its fills here instead, and keeps its strokes.
 */
export class Backdrop
  extends aether.Leaf<typeof backdropStateZ, InternalState>
  implements render.Element<LayoutContext, Layout>
{
  static readonly TYPE = "backdrop";
  static readonly z = backdropStateZ;
  override schema = Backdrop.z;
  readonly passes = PASSES;

  get order(): number {
    return this.state.order;
  }

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.render = render.Context.use(ctx);
    i.requestRender = render.useRequestor(ctx, this.key);
    i.bounds = boundsOf(this.state);
    i.requestRender("layout");
  }

  override afterDelete(): void {
    this.internal.requestRender("layout");
  }

  layout({ viewportScale }: LayoutContext): Layout {
    return { box: viewportScale.box(this.internal.bounds), transform: viewportScale };
  }

  draw({ transform }: Layout): void {
    const canvas = this.internal.render.lower2d;
    canvas.setTransform(transform);
    const { x, y } = box.topLeft(this.state.box);
    for (const { runs, fill } of this.state.shapes) {
      canvas.fillStyle = color.hex(fill);
      canvas.beginPath();
      for (const run of runs) {
        run.forEach((p, i) => {
          if (i === 0) canvas.moveTo(x + p.x, y + p.y);
          else canvas.lineTo(x + p.x, y + p.y);
        });
        canvas.closePath();
      }
      canvas.fill();
    }
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Backdrop.TYPE]: Backdrop };
