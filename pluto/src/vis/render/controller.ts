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
import type { Priority } from "@/vis/render/loop";

export const renderReasonZ = z.enum(["layout", "data", "tool"]);
export type RenderReason = z.infer<typeof renderReasonZ>;

export interface Requestor {
  /**
   * @param priority - Defaults to the priority of reason ({@link priorityOf}). A change
   * that no input made, such as a timer, can ask for low, so it waits for the budget as
   * new data does.
   */
  (reason: RenderReason, priority?: Priority): void;
}

const CONTEXT_KEY = "pluto-vis-renderer";

export const control = (ctx: aether.Context, f: Requestor): void => {
  ctx.set(CONTEXT_KEY, f, false);
};

export const useRequestor = (ctx: aether.Context): Requestor =>
  ctx.get<Requestor>(CONTEXT_KEY);

export const request = (
  ctx: aether.Context,
  reason: RenderReason,
  priority?: Priority,
): void => useRequestor(ctx)(reason, priority);
