// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/bandStrip/BandStrip.css";

import { color } from "@synnaxlabs/x";
import { type ComponentPropsWithRef, type ReactElement, useEffect } from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { bands } from "@/vis/bands/aether";
import { bandStrip } from "@/vis/bandStrip/aether";

const zoneColor = (c: color.Crude): string =>
  color.hex(color.setOpacity(c, color.opacity(c) * bands.ZONE_OPACITY));

export interface BandStripProps
  extends
    Omit<
      z.input<typeof bandStrip.stateZ>,
      "clock" | "scale" | "offNominal" | "stale" | "received"
    >,
    Omit<ComponentPropsWithRef<"div">, "children" | "className" | "style"> {
  aetherKey: string;
  scale: color.Scale;
  /**
   * Called when the value enters or leaves the bands that have a color and are not
   * normal.
   */
  onOffNominalChange?: (offNominal: boolean) => void;
}

/**
 * BandStrip shows where a value sits along the bands of a scale: a faint zone for each
 * band on the page, and the latest value on the canvas. It fills its parent.
 */
export const BandStrip = ({
  aetherKey,
  box,
  source,
  scale,
  stalenessTimeout,
  borderRadius,
  faded,
  onOffNominalChange,
  ...rest
}: BandStripProps): ReactElement => {
  const { reported: offNominal } = Aether.useControlled({
    aetherKey,
    type: bandStrip.BandStrip.TYPE,
    schema: bandStrip.stateZ,
    props: {
      box,
      source,
      clock: bands.clockSource(scale),
      scale,
      stalenessTimeout,
      borderRadius,
      faded,
    },
    select: (state) => state.offNominal,
  });
  useEffect(() => onOffNominalChange?.(offNominal), [offNominal, onOffNominalChange]);
  const sorted = color.sortBands(scale.bands);
  const zones = bands.zones(sorted, bandStrip.extent(sorted));
  return (
    <div className={CSS.B("band-strip")} {...rest}>
      {zones.map(({ band, lower, upper }, i) => {
        const next = sorted.at(i + 1);
        const from = zoneColor(band.color);
        const to = scale.smooth && next != null ? zoneColor(next.color) : from;
        return (
          <div
            key={band.key}
            className={CSS.BE("band-strip", "zone")}
            style={{
              left: `${lower * 100}%`,
              width: `${(upper - lower) * 100}%`,
              background: `linear-gradient(to right, ${from}, ${to})`,
            }}
          />
        );
      })}
    </div>
  );
};
