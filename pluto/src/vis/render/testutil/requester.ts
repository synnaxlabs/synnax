// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import { aether } from "@/aether/aether";
import { render } from "@/vis/render";

const requesterStateZ = z.object({
  reason: render.renderReasonZ.optional(),
  priority: z.enum(["high", "low"]).optional(),
  /** Whether the leaf asks with its own key, as an element of a view does. */
  keyed: z.boolean().optional(),
});

/**
 * A leaf that asks its parent to draw again, for its reason and at its priority, on
 * each update.
 */
export class Requester extends aether.Leaf<typeof requesterStateZ> {
  static readonly TYPE = "canvasTest.Requester";
  override schema = requesterStateZ;

  override afterUpdate(ctx: aether.Context): void {
    const { reason, priority, keyed } = this.state;
    if (reason == null) return;
    render.useRequestor(ctx, keyed === true ? this.key : undefined)(reason, priority);
  }
}
