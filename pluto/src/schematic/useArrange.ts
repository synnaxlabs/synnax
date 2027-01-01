// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import type { direction } from "@synnaxlabs/x";

import { Arrange } from "@/schematic/arrange";
import { layoutOf } from "@/schematic/measure";
import { useRead, useSingleDispatch } from "@/schematic/queries";

/** The arrange operations on a selection, each dispatched as one undoable step. */
export interface Arrangement extends Pick<Arrange.Selection, "sharedGaps"> {
  run: (command: Arrange.Command) => void;
  /** Places the items that can move with the gap between neighbors, from the anchor. */
  setGap: (dir: direction.Direction, gap: number) => void;
  /**
   * Starts a drag that changes every gap, from `from` or from the average gap.
   * @returns a function that changes the gaps by its argument and returns the gap.
   */
  beginSpread: (dir: direction.Direction, from?: number) => (change: number) => number;
}

/**
 * useArrange returns a function that selects the given keys of the schematic in scope
 * to arrange, or null while the schematic is not loaded. It reads the schematic and the
 * canvas when it runs, so its caller does not render when they change, and it works
 * outside the canvas. The pointed node stays still when it is in the selection.
 */
export const useArrange = (): ((
  keys: readonly string[],
  pointed?: string | null,
) => Arrangement | null) => {
  const read = useRead();
  const dispatch = useSingleDispatch();
  const handleError = Status.useErrorHandler();
  return (keys, pointed) => {
    const doc = read();
    if (doc == null) return null;
    const s = Arrange.select({ doc, keys, pointed, layoutOf, handleError });
    const apply = (actions: schematic.Action[]): void => {
      if (actions.length > 0) dispatch(actions);
    };
    return {
      sharedGaps: s.sharedGaps,
      run: (command) => apply(s.run(command)),
      setGap: (dir, gap) => apply(s.setGap(dir, gap)),
      beginSpread: (dir, from) => {
        const spread = s.beginSpread(dir, from);
        return (change) => {
          const { gap, actions } = spread(change);
          apply(actions);
          return gap;
        };
      },
    };
  };
};
