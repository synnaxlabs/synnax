// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { deep } from "@synnaxlabs/x";

import { construct, marksOf, type Merges, shownOf } from "@/table/merge/merge";
import { settle } from "@/table/merge/settle";
import {
  type CellsParams,
  createSelector,
  type KeyParams,
  useRead,
  useSingleDispatch,
} from "@/table/queries";
import { Scope } from "@/table/scope";

// Value equality keeps the reference stable across edits that change no mark, and no
// cell with a mark from empty to filled.
export const useMarks = Scope.bindHook(createSelector(marksOf, deep.equal));

const useBase = ({ key }: KeyParams): Merges => construct(useMarks({ key }));

/** @returns the merged cells of the table in scope. */
export const use = Scope.bindHook(useBase);

const useShownBase = ({ key, cellKeys }: CellsParams): string[] =>
  shownOf(use({ key }), cellKeys);

/** @returns the cells that show: all but the ones that a merged cell covers. */
export const useShown = Scope.bindHook(useShownBase);

const useDispatchBase = ({ key }: KeyParams): ((actions: table.Action[]) => void) => {
  const getCurrent = useRead({ key });
  const dispatch = useSingleDispatch({ key });
  return (actions) => {
    const current = getCurrent();
    if (current == null) return;
    const settled = settle(current, actions);
    if (settled.length > 0) dispatch(settled);
  };
};

/**
 * @returns a function that makes an edit of the table in scope, and keeps its merged
 * cells right after it, in one undo step. An edit that adds, removes, moves, or fills
 * cells goes through it.
 */
export const useDispatch = Scope.bindHook(useDispatchBase);
