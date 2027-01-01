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
// The hooks of the merge package read the queries, which use this file.
import { mergesOf, needOf } from "@/table/merge/merge";
import { widen } from "@/table/sizing";

// steppedIn returns the cells that get a step. One that loses its step needs less room.
const steppedIn = (actions: table.Action[]): Set<string> =>
  new Set(
    actions.flatMap((a) => {
      if (a.type !== "set" || a.set.value == null) return [];
      const [root, , , cell, , field] = a.set.path;
      return root === "rows" && field === "step" ? [cell] : [];
    }),
  );

/**
 * Adds to an edit of a cell what the edit needs of the table. A column too narrow for
 * the step buttons that a setpoint gets widens.
 */
export const preprocess = (
  current: table.Table,
  actions: table.Action[],
): table.Action[] => {
  const stepped = steppedIn(actions);
  if (stepped.size === 0) return actions;
  const edited = after(current, actions);
  const { rows, columns } = edited;
  const merges = mergesOf(edited);
  const needs = rows.flatMap(({ cells }) =>
    cells.flatMap(({ key, config }, x) =>
      stepped.has(key)
        ? [needOf(merges, columns, key, { x, width: Cell.minWidthOf(config) })]
        : [],
    ),
  );
  return [...actions, ...widen(columns, needs)];
};
