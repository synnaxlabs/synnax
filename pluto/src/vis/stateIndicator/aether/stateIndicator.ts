// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, strings } from "@synnaxlabs/x";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { staleness } from "@/vis/staleness/aether";

const stateMappingZ = z.object({
  key: z.string(),
  value: z.number(),
});

export const stateZ = staleness.stateZ.extend({
  /** The option that the value matches, or null when none does. */
  key: z.string().nullable().default(null),
  /** Set when the source has a value that matches none of one or more options. */
  unmatched: z.boolean().default(false),
  options: z.array(stateMappingZ).default([]),
  source: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
});

/**
 * @returns the option that a sample names. A float32 channel cannot hold a number such
 * as 4.2, so a sample also names the option that it is the nearest float32 of, as it is
 * or as the shortest text of that float32.
 */
export const optionOf = <O extends { value: number }>(
  options: O[],
  sample: number | null,
): O | undefined => {
  const exact = options.find((o) => o.value === sample);
  // Two large integers can share the nearest float32, so an integer matches only
  // itself.
  if (exact != null || Number.isInteger(sample)) return exact;
  return options.find(
    ({ value }) =>
      Math.fround(value) === sample ||
      Number(strings.formatFloat(value, 32)) === sample,
  );
};

interface InternalState {
  source: telem.NumberSource;
  stopListening: destructor.Destructor;
  staleness: staleness.Registration;
}

export class StateIndicator extends aether.Leaf<typeof stateZ, InternalState> {
  static readonly TYPE = "StateIndicator";
  static readonly z = stateZ;

  override schema = StateIndicator.z;

  override afterUpdate(ctx: aether.Context): void {
    const { internal: i } = this;
    i.source = telem.useSource(ctx, this.state.source, i.source);
    i.staleness = staleness.useStateRegistration(ctx, i.staleness, this, i.source);
    this.updateMatchedOption();
    i.stopListening?.();
    i.stopListening = i.source.onChange(() => {
      i.staleness.received();
      this.updateMatchedOption();
    });
  }

  private updateMatchedOption(): void {
    const { data, mismatched } = this.internal.source.value();
    const nextValue = mismatched === true ? NaN : data;
    const matched = optionOf(this.state.options, nextValue);
    const key = matched?.key ?? null;
    const unmatched = this.state.options.length > 0 && key == null && !isNaN(nextValue);
    if (key === this.state.key && unmatched === this.state.unmatched) return;
    this.setState((p) => ({ ...p, key, unmatched }));
  }

  override afterDelete(): void {
    this.internal.stopListening?.();
    this.internal.staleness?.cleanup();
    this.internal.source.cleanup?.();
  }
}

export const REGISTRY: aether.ComponentRegistry = {
  [StateIndicator.TYPE]: StateIndicator,
};
