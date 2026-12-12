// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { xy } from "@synnaxlabs/x";

import { render } from "@/vis/render";

/**
 * Runs one frame of element: lays it out with ctx, asks it for a hit at point from its
 * top pass down, draws each of its passes on the canvases of ctx, and runs its side
 * effects. An error that a draw throws stops the frame.
 * @returns the layout of the frame.
 */
export const frame = <C extends render.LayoutContext, L, H, P>(
  element: render.Element<C, L, H, P>,
  ctx: C,
  point: xy.XY | null = null,
): L => {
  const layout = element.layout(ctx);
  const en = render.entry(element, layout);
  if (point != null) render.findHit(element.passes, [en], point);
  element.passes.forEach((pass) => {
    if (ctx.canvases.includes(pass.canvas)) en.draw(pass);
  });
  en.afterDraw();
  return layout;
};
