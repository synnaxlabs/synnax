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
import type { Priority } from "@/vis/render/loop";

export const renderReasonZ = z.enum(["layout", "data", "tool"]);
export type RenderReason = z.infer<typeof renderReasonZ>;

/** Asks the view above a component for a frame. */
export interface Requestor {
  /**
   * @param priority - Defaults to the priority of reason ({@link priorityOf}). A change
   * that no input made, such as a timer, can ask for low, so it waits for the budget as
   * new data does.
   */
  (reason: RenderReason, priority?: Priority): void;
}

/**
 * Takes the frame requests of the components below a view. priority is that of the
 * {@link Requestor}. key names the element that changed, and is absent when the change
 * can reach any part of the view.
 */
export interface Controller {
  (reason: RenderReason, priority?: Priority, key?: string): void;
}

const CONTEXT_KEY = aether.createContextKey<Controller>("pluto-vis-renderer");

export const control = (ctx: aether.Context, f: Controller): void => {
  ctx.set(CONTEXT_KEY, f, false);
};

/**
 * @returns a requestor that asks the view above for a frame. With key, each request
 * names the element with that key, so the view can redraw only what it changed.
 */
export const useRequestor = (ctx: aether.Context, key?: string): Requestor => {
  const f = ctx.get(CONTEXT_KEY);
  return key == null ? f : (reason, priority) => f(reason, priority, key);
};

export const request = (
  ctx: aether.Context,
  reason: RenderReason,
  priority?: Priority,
): void => useRequestor(ctx)(reason, priority);
