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
import { telem } from "@/telem/aether";

const MODES = ["fire", "momentary", "pulse"] as const;
export const modeZ = z.enum(MODES);

export type Mode = z.infer<typeof modeZ>;

export const buttonStateZ = z.object({
  sink: telem.numberSinkSpecZ.default(telem.noopNumericSinkSpec),
  mode: modeZ.default("fire"),
});

export const buttonMethodsZ = {
  onMouseDown: z.function({ input: z.tuple([]), output: z.void() }),
  onMouseUp: z.function({ input: z.tuple([]), output: z.void() }),
};

interface InternalState {
  sink: telem.NumberSink;
  /** The sink that a momentary press holds at 1, until the press ends. */
  held?: telem.NumberSink;
}

export class Button
  extends aether.Leaf<typeof buttonStateZ, InternalState, typeof buttonMethodsZ>
  implements aether.HandlersFromSchema<typeof buttonMethodsZ>
{
  static readonly TYPE = "Button";
  static readonly METHODS = buttonMethodsZ;
  static readonly z = buttonStateZ;

  override schema = buttonStateZ;
  override methods = buttonMethodsZ;

  override afterUpdate(ctx: aether.Context): void {
    const { sink: sinkProps } = this.state;
    this.internal.sink = telem.useSink(ctx, sinkProps, this.internal.sink);
  }

  onMouseDown(): void {
    const { mode } = this.state;
    const { sink } = this.internal;
    if (mode === "momentary") {
      this.internal.held = sink;
      sink.set(1);
    } else if (mode === "pulse") sink.set(1, 0);
  }

  onMouseUp(): void {
    if (this.internal.held != null) return this.endHold();
    const { mode } = this.state;
    if (mode === "fire") this.internal.sink.set(1);
    else if (mode === "momentary") this.internal.sink.endHold(0);
  }

  private endHold(): void {
    this.internal.held?.endHold(0);
    this.internal.held = undefined;
  }

  override afterDelete(): void {
    // A deleted button gets no mouse up.
    this.endHold();
    this.internal.sink.cleanup?.();
  }
}

export const REGISTRY: aether.ComponentRegistry = { [Button.TYPE]: Button };
