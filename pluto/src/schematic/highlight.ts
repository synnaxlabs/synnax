// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { context } from "@synnaxlabs/lyra/context";
import { useEffect, useRef, useSyncExternalStore } from "react";

/** HighlightStore holds the keys of the symbols and lines that a schematic outlines. */
export interface HighlightStore {
  subscribe: (onChange: () => void) => () => void;
  has: (key: string) => boolean;
  set: (keys: readonly string[]) => void;
}

export const createHighlightStore = (): HighlightStore => {
  let keys: ReadonlySet<string> = new Set();
  const listeners = new Set<() => void>();
  return {
    subscribe: (onChange) => {
      listeners.add(onChange);
      return () => {
        listeners.delete(onChange);
      };
    },
    has: (key) => keys.has(key),
    set: (next) => {
      if (next.length === keys.size && next.every((k) => keys.has(k))) return;
      keys = new Set(next);
      listeners.forEach((f) => f());
    },
  };
};

const [HighlightContext, useHighlightContext] = context.create<HighlightStore>({
  displayName: "Schematic.HighlightContext",
  providerName: "Schematic.Schematic",
});

export { HighlightContext };

/** useHighlighted returns whether the schematic outlines the symbol or line. */
export const useHighlighted = (key: string): boolean => {
  const store = useHighlightContext("Schematic.useHighlighted");
  return useSyncExternalStore(store.subscribe, () => store.has(key));
};

/**
 * @returns a function that outlines the symbols and lines of the keys on the schematic,
 * in place of the ones it outlined before. An empty list clears the outline, and so
 * does an unmount of the caller while its outline shows. Call it from a child of the
 * schematic.
 */
export const useHighlight = (): ((keys: readonly string[]) => void) => {
  const store = useHighlightContext("Schematic.useHighlight");
  // An element that goes away under the pointer gets no mouse leave.
  const shownRef = useRef(false);
  useEffect(
    () => () => {
      if (shownRef.current) store.set([]);
    },
    [store],
  );
  return (keys) => {
    shownRef.current = keys.length > 0;
    store.set(keys);
  };
};
