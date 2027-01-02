// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";

import { after } from "@/table/after";
import { Cell } from "@/table/cells";
import { Merge } from "@/table/merge";
import { widen } from "@/table/sizing";

// The settings of a cell that change the width it needs.
const FIELDS = ["level", "step"];

// changedIn returns the cells whose width can need more room after an edit.
const changedIn = (actions: table.Action[]): Set<string> =>
  new Set(
    actions.flatMap((a) => {
      if (a.type !== "set") return [];
      const [root, , , cell, , field] = a.set.path;
      return root === "rows" && FIELDS.includes(field) ? [cell] : [];
    }),
  );

/** @returns whether a cell needs more width with the next config. */
export const needsMoreRoom = (config: Cell.Config, next: Cell.Config): boolean =>
  Cell.minWidthOf(next) > Cell.minWidthOf(config);

/**
 * @returns the actions of an edit, and the ones that widen each column too narrow for a
 * cell that the edit makes larger, such as a setpoint that gets a step.
 */
export const makeRoom = (
  current: table.Table,
  actions: table.Action[],
): table.Action[] => {
  const changed = changedIn(actions);
  if (changed.size === 0) return actions;
  const before = new Map(
    current.rows.flatMap(({ cells }) => cells.map(({ key, config }) => [key, config])),
  );
  const edited = after(current, actions);
  const { rows, columns } = edited;
  const merges = Merge.mergesOf(edited);
  const needs = rows.flatMap(({ cells }) =>
    cells.flatMap(({ key, config }, x) => {
      const old = changed.has(key) ? before.get(key) : undefined;
      if (old == null || !needsMoreRoom(old, config)) return [];
      return [
        Merge.needOf(merges, columns, key, { x, width: Cell.minWidthOf(config) }),
      ];
    }),
  );
  return [...actions, ...widen(columns, needs)];
};
