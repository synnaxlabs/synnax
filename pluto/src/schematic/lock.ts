// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, type schematic } from "@synnaxlabs/client";

import { Group } from "@/schematic/group";
import { useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";

/** Lock sets the locks of the symbols and groups of a schematic, each as one step. */
export interface Lock {
  /** set locks or unlocks the symbols and groups among the keys that act alone. */
  set: (keys: readonly string[], locked: boolean) => void;
  /** toggle locks the keys, or unlocks them when {@link Group.isLocked} holds. */
  toggle: (keys: readonly string[]) => void;
  /** unlockAll unlocks every locked symbol and group. */
  unlockAll: () => void;
}

/**
 * useLock returns the lock edits of the schematic. Each edit reads the schematic when
 * it runs, so the caller does not render again on each change of the schematic.
 */
export const useLock = (): Lock => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const edit = (actionsOf: (s: schematic.Schematic) => schematic.Action[]) => {
    const s = client?.schematics.watch({ key }).getCached();
    if (!query.isLive(s)) return;
    const actions = actionsOf(s);
    if (actions.length > 0) dispatch(actions);
  };
  return {
    set: (keys, locked) =>
      edit(({ nodes, edges }) =>
        Group.lockActions({ nodes, lines: edges, keys, locked }),
      ),
    toggle: (keys) =>
      edit(({ nodes, edges }) => Group.lockActions({ nodes, lines: edges, keys })),
    unlockAll: () => edit(({ nodes }) => Group.unlockActions(nodes)),
  };
};
