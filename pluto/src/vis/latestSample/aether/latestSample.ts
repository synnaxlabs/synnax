// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { destructor, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";

// A sensor that is not connected can write NaN, which z.number refuses.
const valueZ = z.custom<number>((v) => typeof v === "number");

const sampleZ = z.object({
  time: TimeStamp.z,
  value: valueZ,
  /** The unit that the value is in, which can differ from that of its channel. */
  unit: z.string().optional(),
  /** The value of the second source at the same time, if it has one. */
  paired: valueZ.optional(),
  /** The unit that the paired value is in. */
  pairedUnit: z.string().optional(),
});

/** The newest sample of a source. */
export interface Sample extends z.infer<typeof sampleZ> {}

export const stateZ = z.object({
  source: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  /** A second source, whose value each report holds when its time is the same. */
  paired: telem.numberSourceSpecZ.optional(),
  /** The least sample time between two reports. */
  interval: TimeSpan.z.default(TimeSpan.SECOND),
  sample: sampleZ.nullable().default(null),
});

interface InternalState {
  source: telem.NumberSource;
  paired?: telem.NumberSource;
  stopListening: destructor.Destructor;
}

/**
 * Reports the source's newest sample, at most once per interval. A paired value that
 * arrives after the report of its sample is reported at once.
 */
export class LatestSample extends aether.Leaf<typeof stateZ, InternalState> {
  static readonly TYPE = "LatestSample";
  static readonly z = stateZ;

  override schema = LatestSample.z;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    const { source, paired } = this.state;
    i.source = telem.useSource(ctx, source, i.source);
    if (paired != null) i.paired = telem.useSource(ctx, paired, i.paired);
    i.stopListening?.();
    const report = () => this.report();
    const stops = [i.source.onChange(report), i.paired?.onChange(report)];
    i.stopListening = () => destructor.unwind(...stops);
    this.report();
  }

  private report(): void {
    const { source, paired: other } = this.internal;
    const { end, data: value, unit } = source.value();
    // Reads both sources before a return, since the first read opens a stream.
    const pair = other?.value();
    if (end == null) return;
    const paired = pair?.end?.equals(end) ? pair.data : undefined;
    const { sample, interval } = this.state;
    if (sample != null && end.valueOf() - sample.time.valueOf() < interval.valueOf()) {
      const completes =
        paired != null && sample.paired == null && end.equals(sample.time);
      if (!completes) return;
    }
    const next = { time: end, value, unit, paired, pairedUnit: pair?.unit };
    this.setState((p) => ({ ...p, sample: next }));
  }

  override afterDelete(): void {
    const { internal: i } = this;
    i.stopListening?.();
    i.source.cleanup?.();
    i.paired?.cleanup?.();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [LatestSample.TYPE]: LatestSample,
};
