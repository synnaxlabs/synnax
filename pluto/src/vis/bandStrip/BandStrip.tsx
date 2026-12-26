// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/bandStrip/BandStrip.css";

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { color } from "@synnaxlabs/x";
import {
  type ComponentPropsWithRef,
  type ReactElement,
  useEffect,
  useSyncExternalStore,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { telem } from "@/telem/aether";
import { bandStrip } from "@/vis/bandStrip/aether";

const ZONE_OPACITY = 0.22;

const zoneColor = (c: color.Crude): string =>
  color.hex(color.setOpacity(c, color.opacity(c) * ZONE_OPACITY));

export interface BandStripProps
  extends
    Omit<z.input<typeof bandStrip.stateZ>, "clock" | "scale" | "offNominal">,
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
 * band on the page, and a fill to the latest value on the canvas. It fills its parent.
 */
export const BandStrip = ({
  aetherKey,
  box,
  source,
  scale,
  stale,
  borderRadius,
  faded,
  onOffNominalChange,
  ...rest
}: BandStripProps): ReactElement => {
  const bands = color.sortBands(scale.bands);
  const clock = bands.some((b) => b.flashing)
    ? telem.flashClock()
    : telem.noopNumericSourceSpec;
  const memoProps = useMemoDeepEqual({
    box,
    source,
    clock,
    scale,
    stale,
    borderRadius,
    faded,
  });
  const { setState, subscribe, getSnapshot } = Aether.useLifecycle({
    aetherKey,
    type: bandStrip.BandStrip.TYPE,
    schema: bandStrip.stateZ,
    initialState: memoProps,
  });
  useEffect(
    () => setState((state) => ({ ...state, ...memoProps })),
    [memoProps, setState],
  );
  const offNominal = useSyncExternalStore(subscribe, () => getSnapshot().offNominal);
  useEffect(() => onOffNominalChange?.(offNominal), [offNominal, onOffNominalChange]);
  const extent = bandStrip.extent(bands);
  return (
    <div className={CSS.B("band-strip")} {...rest}>
      {bands.map((band, i) => {
        const next = bands.at(i + 1);
        const start = bandStrip.position(extent, band.threshold);
        const end = next == null ? 1 : bandStrip.position(extent, next.threshold);
        const from = zoneColor(band.color);
        const to = scale.smooth && next != null ? zoneColor(next.color) : from;
        return (
          <div
            key={band.key}
            className={CSS.BE("band-strip", "zone")}
            style={{
              left: `${start * 100}%`,
              width: `${(end - start) * 100}%`,
              background: `linear-gradient(to right, ${from}, ${to})`,
            }}
          />
        );
      })}
    </div>
  );
};
