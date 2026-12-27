// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { observe, xy } from "@synnaxlabs/x";
import { createContext, use, useSyncExternalStore } from "react";

/** Placement is where the icons that nobody placed draw. */
export interface Placement {
  /** scale keeps an icon large enough to click on a schematic that is zoomed out. */
  scale: number;
  /** spots holds the top left of each icon from the top left of its node. */
  spots: ReadonlyMap<string, xy.XY>;
}

const same = (a: Placement, b: Placement): boolean =>
  a.scale === b.scale &&
  a.spots.size === b.spots.size &&
  [...b.spots].every(([key, at]) => {
    const prev = a.spots.get(key);
    return prev != null && xy.equals(prev, at);
  });

/** PlacementStore holds where the icons of one schematic draw. */
export class PlacementStore {
  private placement: Placement = { scale: 1, spots: new Map() };
  private readonly observer = new observe.Observer<void>();

  readonly subscribe = (onChange: () => void): (() => void) =>
    this.observer.onChange(onChange);

  readonly getScale = (): number => this.placement.scale;

  /** @returns where a symbol's icon draws, and undefined before the first layout. */
  getSpot(key: string): xy.XY | undefined {
    return this.placement.spots.get(key);
  }

  set(next: Placement): void {
    const { spots } = this.placement;
    if (same(this.placement, next)) return;
    // A spot that stays keeps its identity, so only the icons that move draw again.
    const kept = [...next.spots].map(([key, at]): [string, xy.XY] => {
      const prev = spots.get(key);
      return [key, prev != null && xy.equals(prev, at) ? prev : at];
    });
    this.placement = { scale: next.scale, spots: new Map(kept) };
    this.observer.notify();
  }
}

export const PlacementContext = createContext<PlacementStore | null>(null);
PlacementContext.displayName = "Schematic.ControlPlacementContext";

const subscribeNone = (): (() => void) => () => {};

/** @returns where the icon of a symbol draws, and its scale. */
export const useSpot = (key: string): { scale: number; spot?: xy.XY } => {
  const store = use(PlacementContext);
  const subscribe = store?.subscribe ?? subscribeNone;
  const scale = useSyncExternalStore(subscribe, () => store?.getScale() ?? 1);
  const spot = useSyncExternalStore(subscribe, () => store?.getSpot(key));
  return { scale, spot };
};
