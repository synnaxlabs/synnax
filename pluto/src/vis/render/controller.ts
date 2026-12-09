// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import * as z from "zod";

import type { aether } from "@/aether/aether";

export const renderReasonZ = z.enum(["layout", "data", "tool"]);
export type RenderReason = z.infer<typeof renderReasonZ>;

/** Asks the view above a component for a frame. */
export interface Requestor {
  (reason: RenderReason): void;
}

/**
 * Takes the frame requests of the components below a view. key names the element that
 * changed, and is absent when the change can reach any part of the view.
 */
export interface Controller {
  (reason: RenderReason, key?: string): void;
}

const CONTEXT_KEY = "pluto-vis-renderer";

export const control = (ctx: aether.Context, f: Controller): void => {
  ctx.set(CONTEXT_KEY, f, false);
};

/**
 * @returns a requestor that asks the view above for a frame. With key, each request
 * names the element with that key, so the view can redraw only what it changed.
 */
export const useRequestor = (ctx: aether.Context, key?: string): Requestor => {
  const f = ctx.get<Controller>(CONTEXT_KEY);
  return key == null ? f : (reason) => f(reason, key);
};

export const request = (ctx: aether.Context, reason: RenderReason): void =>
  useRequestor(ctx)(reason);
