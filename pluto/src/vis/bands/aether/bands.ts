// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, type destructor } from "@synnaxlabs/x";
import * as z from "zod";

import type { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import type { live } from "@/vis/live/aether";
import { staleness } from "@/vis/staleness/aether";

/** stateZ is the state that a component adds to match its value to threshold bands. */
export const stateZ = z.object({
  // scale holds the bands, in the unit that the source of the value was asked for.
  scale: color.scaleZ,
  // clock ticks at each half of a flash. Without it, no band flashes.
  clock: telem.numberSourceSpecZ.default(telem.noopNumericSourceSpec),
  // offNominal is whether the latest value is in a band that has a color and is not
  // normal. Bands sets it.
  offNominal: z.boolean().default(false),
});

interface State extends z.infer<typeof stateZ> {
  stale: boolean;
}

interface Leaf<S extends State> {
  readonly state: S;
  setState: (next: (prev: S) => S) => void;
}

/** The strength of the color in the second half of a flash. */
export const FLASH_OPACITY = 0.25;
/** The strength of the good values on a track in the color of a band. */
export const NOMINAL_OPACITY = 0.6;
/** The strength of the bands on a track that does not take their color. */
export const ZONE_OPACITY = 0.22;

/**
 * @returns fill over ground at a part of its own strength, so a weak fill is never
 * stronger than the fill itself, whose color can be translucent.
 */
export const weaken = (
  fill: color.Color,
  ground: color.Color,
  strength: number,
): color.Color => color.over(fill, ground, color.opacity(fill) * strength);

/** @returns the source that flashes the bands of a scale, if any of them flashes. */
export const clockSource = (scale: color.Scale): telem.NumberSourceSpec =>
  scale.bands.some(({ flashing }) => flashing)
    ? telem.flashClock()
    : telem.noopNumericSourceSpec;

/**
 * Bands matches the live value of a component to threshold bands, tells the page when
 * the value leaves the good ones, and draws again at each half of a flash.
 */
export class Bands<S extends State = State> {
  /** The bands, in ascending order of threshold. */
  readonly sorted: color.Band[];
  private readonly scale: color.Scale;
  private readonly isStale: () => boolean;
  private readonly report: (offNominal: boolean) => void;
  private readonly live: live.Live<number>;
  private readonly clock: telem.NumberSource;
  private readonly stopClock: destructor.Destructor;

  /**
   * Call it in each afterUpdate of the leaf, after its live value, and keep the result
   * for the next.
   * @param prev - The result of the last call, which the new one takes over.
   */
  constructor(
    ctx: aether.Context,
    prev: Bands | undefined,
    leaf: Leaf<S>,
    live: live.Live<number>,
  ) {
    const { scale, clock } = leaf.state;
    this.sorted = color.sortBands(scale.bands);
    this.scale = { ...scale, bands: this.sorted };
    this.isStale = () => leaf.state.stale;
    this.report = (offNominal) => {
      if (offNominal !== leaf.state.offNominal)
        leaf.setState((s) => ({ ...s, offNominal }));
    };
    this.live = live;
    this.sync();
    this.clock = telem.useSource(ctx, clock, prev?.clock);
    prev?.stopClock();
    this.stopClock = this.clock.onChange(() => {
      if (this.flashes(this.match())) live.requestRender("data");
    });
  }

  /** Matches the latest value to the bands. */
  match(): color.ScaleMatch | null {
    const { data, mismatched } = this.live.source.value();
    // The bands are in the unit that the source was asked for.
    return mismatched === true ? null : color.matchScale(this.scale, data);
  }

  /**
   * Tells the page whether the latest value is off nominal. Call it for each new value.
   * Only a change crosses to the page, so any other value costs it nothing.
   */
  sync(): void {
    const band = this.match()?.band;
    this.report(band != null && color.isOffNominal(band));
  }

  private flashes(match: color.ScaleMatch | null): boolean {
    return match?.band.flashing === true && !this.isStale();
  }

  /**
   * @returns c as a track shows it now for match: weaker while the value is stale or in
   * the second half of a flash.
   */
  paint(c: color.Color, match: color.ScaleMatch | null): color.Color {
    const { gray } = this.live.theme.colors;
    if (this.isStale()) return weaken(c, gray.l1, staleness.OPACITY);
    if (this.flashes(match) && this.clock.value().data % 2 === 1)
      return weaken(c, gray.l1, FLASH_OPACITY);
    return c;
  }

  /** Releases the clock. */
  cleanup(): void {
    this.stopClock();
    this.clock.cleanup?.();
  }
}
