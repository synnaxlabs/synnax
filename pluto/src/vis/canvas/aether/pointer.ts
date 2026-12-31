// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { aether } from "@/aether/aether";
import { render } from "@/vis/render";

/**
 * Carries the pointer that main sends into the canvas's {@link render.PointerContext}.
 */
export class Pointer extends aether.Leaf<typeof render.pointerStateZ> {
  static readonly TYPE = "canvas.Pointer";
  override schema = render.pointerStateZ;

  override afterUpdate(ctx: aether.Context): void {
    render.PointerContext.use(ctx).set(this.state);
  }
}
