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

const stepOf = (config: Cell.Config): number | undefined =>
  "step" in config ? config.step : undefined;

/** @returns whether a cell with a config gets a step, or another one, from the next. */
export const getsStep = (config: Cell.Config, next: Cell.Config): boolean => {
  const step = stepOf(next);
  return step != null && step !== stepOf(config);
};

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
 * @returns the actions of an edit, and the ones that widen each column too narrow for
 * the step buttons of a setpoint that gets a step.
 */
export const widenForSteps = (
  current: table.Table,
  actions: table.Action[],
): table.Action[] => {
  const stepped = steppedIn(actions);
  if (stepped.size === 0) return actions;
  const edited = after(current, actions);
  const { rows, columns } = edited;
  const merges = Merge.mergesOf(edited);
  const needs = rows.flatMap(({ cells }) =>
    cells.flatMap(({ key, config }, x) =>
      stepped.has(key)
        ? [Merge.needOf(merges, columns, key, { x, width: Cell.minWidthOf(config) })]
        : [],
    ),
  );
  return [...actions, ...widen(columns, needs)];
};
