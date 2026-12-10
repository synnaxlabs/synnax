// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { status } from "@synnaxlabs/client";
import { control, deep, type destructor } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";

export const chipStatusDetailsZ = z
  .object({
    authority: control.authorityZ.optional(),
    valid: z.boolean().optional(),
  })
  .default({ authority: undefined, valid: false });

export const chipStateZ = z.object({
  status: status.statusZ({ details: chipStatusDetailsZ }),
  sink: telem.booleanSinkSpecZ.default(telem.noopBooleanSinkSpec),
  source: telem.statusSourceSpecZ.default(telem.noopStatusSourceSpec),
});

export const chipMethodsZ = {
  toggle: z.function({ input: z.tuple([]), output: z.void() }),
};

interface InternalState {
  source: telem.StatusSource<typeof chipStatusDetailsZ>;
  sink: telem.BooleanSink;
  stopListening: destructor.Destructor;
}

export class Chip
  extends aether.Leaf<typeof chipStateZ, InternalState, typeof chipMethodsZ>
  implements aether.HandlersFromSchema<typeof chipMethodsZ>
{
  static readonly TYPE = "Chip";
  static readonly METHODS = chipMethodsZ;

  override schema = chipStateZ;
  override methods = chipMethodsZ;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    const { sink, source } = this.state;
    i.source = telem.useSource(ctx, source, i.source);
    i.sink = telem.useSink(ctx, sink, i.sink);
    this.updateEnabledState();
    i.stopListening?.();
    i.stopListening = i.source.onChange(() => this.updateEnabledState());
  }

  private updateEnabledState(): void {
    const nextStatus = this.internal.source.value().data;
    if (!deep.equal(nextStatus, this.state.status))
      this.setState((p) => ({ ...p, status: nextStatus }));
  }

  /** Takes absolute control, or releases it when the chip already holds it. */
  toggle(): void {
    this.internal.sink.set(
      this.state.status.details?.authority !== control.ABSOLUTE_AUTHORITY,
    );
  }

  override afterDelete(): void {
    this.internal.stopListening();
    this.internal.source.cleanup?.();
    this.internal.sink.cleanup?.();
  }

  render(): void {}
}
