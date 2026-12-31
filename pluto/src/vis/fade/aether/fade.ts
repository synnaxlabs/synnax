// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, TimeSpan } from "@synnaxlabs/x";
import * as z from "zod";

/** How much of its color a faded part keeps over the ground. */
export const STRENGTH = 0.25;
/** How much of its saturation a faded part keeps. */
export const SATURATION = 0.45;
// The stylesheets of the symbols and lines of a schematic hold the same time.
const DURATION = TimeSpan.milliseconds(160).milliseconds;

/** stateZ is the state that a component adds so its owner can fade it. */
export const stateZ = z.object({
  // faded draws the component weak and gray, to leave the eye on what is around it.
  faded: z.boolean().default(false),
});

/** @returns the color that ink draws in, which keeps its hue. */
export const ink = (c: color.Color, faded: boolean): color.Color =>
  faded ? color.saturate(c, SATURATION) : c;

/** Fade eases the opacity of a component on the canvas as it fades and returns. */
export class Fade {
  private target = 1;
  private from = 1;
  private current = 1;
  // The time that the ease began. Null before the first update, which does not ease.
  private start: number | null = null;

  update(faded: boolean): void {
    const target = faded ? STRENGTH : 1;
    if (this.start == null) {
      this.from = target;
      this.current = target;
      this.start = -Infinity;
    } else if (target !== this.target) {
      this.from = this.current;
      this.start = performance.now();
    }
    this.target = target;
  }

  private get progress(): number {
    if (this.start == null) return 1;
    return Math.min(1, (performance.now() - this.start) / DURATION);
  }

  /** Moves the ease to now. Call it once in each layout. */
  step(): void {
    this.current = this.target + (this.from - this.target) * (1 - this.progress) ** 2;
  }

  /** The opacity to draw the component at, as of the last step. */
  get opacity(): number {
    return this.current;
  }

  /**
   * Whether the component must draw again to finish the ease. It reads the last step,
   * not the clock, so a slow frame never leaves the component short of its opacity.
   */
  get easing(): boolean {
    return this.current !== this.target;
  }
}
