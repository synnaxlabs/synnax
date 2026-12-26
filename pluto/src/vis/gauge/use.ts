// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { useEffect, useSyncExternalStore } from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { gauge } from "@/vis/gauge/aether";

export const colorFallback = gauge.colorFallback;

type State = z.input<typeof gauge.Gauge.z>;

export interface UseProps
  extends Omit<State, "color" | "stale" | "received">, Partial<Pick<State, "color">> {
  aetherKey: string;
}

export interface UseReturn {
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
}

export const use = ({
  aetherKey,
  box,
  telem,
  color,
  precision,
  minWidth,
  level = "small",
  notation,
  location,
  units,
  bounds,
  barWidth,
  stalenessTimeout,
  faded,
}: UseProps): UseReturn => {
  const memoProps = useMemoDeepEqual({
    box,
    telem,
    color,
    precision,
    level,
    minWidth,
    notation,
    location,
    units,
    bounds,
    barWidth,
    stalenessTimeout,
    faded,
  });
  const { setState, subscribe, getSnapshot } = Aether.useLifecycle({
    aetherKey,
    type: gauge.Gauge.TYPE,
    schema: gauge.Gauge.z,
    initialState: memoProps,
  });
  useEffect(() => setState((prev) => ({ ...prev, ...memoProps })), [memoProps]);
  // Selects only the two booleans, so a state push re-renders only on a transition.
  const stale = useSyncExternalStore(subscribe, () => getSnapshot().stale);
  const received = useSyncExternalStore(subscribe, () => getSnapshot().received);
  return { stale, received };
};
