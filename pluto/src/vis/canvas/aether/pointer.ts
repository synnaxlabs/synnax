// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, observe, xy } from "@synnaxlabs/x";
import { z } from "zod";

import { aether } from "@/aether/aether";
import { CSS } from "@/css";

export const pointerStateZ = z.object({
  /** The pointer in canvas pixels, or null when it is over no target. */
  position: xy.xyZ.or(z.null()),
  /** The Aether path of the component whose element the pointer is over, or null. */
  target: z.array(z.string()).or(z.null()),
});

export interface PointerState extends z.infer<typeof pointerStateZ> {}

export const ZERO_POINTER_STATE: PointerState = { position: null, target: null };

const startsWith = (path: readonly string[], prefix: readonly string[]): boolean =>
  prefix.length <= path.length && prefix.every((key, i) => path[i] === key);

/**
 * The pointer of one canvas, as main last sent it. Main sends at most one move per
 * frame.
 */
export class PointerContext implements observe.Observable<PointerState> {
  private static readonly CONTEXT_KEY = CSS.B("canvas-pointer");
  private readonly observer = new observe.Observer<PointerState>();
  private state: PointerState = ZERO_POINTER_STATE;

  /** Publishes a new pointer to the descendants of the component that owns ctx. */
  static create(ctx: aether.Context): PointerContext {
    const pointer = new PointerContext();
    ctx.set(PointerContext.CONTEXT_KEY, pointer);
    return pointer;
  }

  /** @throws {Error} if no parent published a pointer. */
  static use(ctx: aether.Context): PointerContext {
    return ctx.get<PointerContext>(PointerContext.CONTEXT_KEY);
  }

  get value(): PointerState {
    return this.state;
  }

  /**
   * @returns the pointer in canvas pixels when it is over the element of the component
   * at the path or of one of its parents, or null.
   */
  at(path: readonly string[]): xy.XY | null {
    const { position, target } = this.state;
    return target != null && startsWith(path, target) ? position : null;
  }

  /**
   * @returns true when the pointer is over the element of the component at the path or
   * of one of its children.
   */
  within(path: readonly string[]): boolean {
    const { target } = this.state;
    return target != null && startsWith(target, path);
  }

  onChange(handler: observe.Handler<PointerState>): destructor.Destructor {
    return this.observer.onChange(handler);
  }

  set(state: PointerState): void {
    if (state === this.state) return;
    this.state = state;
    this.observer.notify(state);
  }
}

interface InternalState {
  pointer: PointerContext;
}

/** Carries the pointer that main sends into the canvas's {@link PointerContext}. */
export class Pointer extends aether.Leaf<typeof pointerStateZ, InternalState> {
  static readonly TYPE = "canvas.Pointer";
  override schema = pointerStateZ;

  override afterUpdate(ctx: aether.Context): void {
    this.internal.pointer = PointerContext.use(ctx);
    this.internal.pointer.set(this.state);
  }
}
