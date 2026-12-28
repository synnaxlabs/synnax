// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";

// A sensor that is not connected can write NaN, which z.number refuses.
const valueZ = z.custom<number>((v) => typeof v === "number");

const sampleZ = z.object({ time: TimeStamp.z, value: valueZ });

/** The newest sample of a source. */
export interface Sample extends z.infer<typeof sampleZ> {}

export const stateZ = z.object({
  source: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  /** The least sample time between two reports. */
  interval: TimeSpan.z.default(TimeSpan.SECOND),
  sample: sampleZ.nullable().default(null),
});

interface InternalState {
  source: telem.NumberSource;
  stopListening: destructor.Destructor;
}

/** Reports the source's newest sample, at most once per interval. */
export class LatestSample extends aether.Leaf<typeof stateZ, InternalState> {
  static readonly TYPE = "LatestSample";
  static readonly z = stateZ;

  override schema = LatestSample.z;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.source = telem.useSource(ctx, this.state.source, i.source);
    i.stopListening?.();
    i.stopListening = i.source.onChange(() => this.report());
    this.report();
  }

  private report(): void {
    const { end, data } = this.internal.source.value();
    if (end == null) return;
    const { sample, interval } = this.state;
    if (sample != null && end.valueOf() - sample.time.valueOf() < interval.valueOf())
      return;
    this.setState((p) => ({ ...p, sample: { time: end, value: data } }));
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListening?.();
    i.source.cleanup?.();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [LatestSample.TYPE]: LatestSample,
};
