// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";

import {
  construct,
  type Marked,
  marksOf,
  type Merges,
  shownOf,
} from "@/table/merge/merge";
import { type CellsParams, createSelector, type KeyParams } from "@/table/queries";
import { Scope } from "@/table/scope";

// Value equality keeps the reference stable across edits that change no mark, and no
// cell with a mark from empty to filled.
const useMarksBase: (params: KeyParams) => Marked[][] = createSelector(
  marksOf,
  deep.equal,
);

/** @returns the cells of each row that hold the mark of a merged cell. */
export const useMarks = Scope.bindHook(useMarksBase);

const useBase = ({ key }: KeyParams): Merges => construct(useMarks({ key }));

/** @returns the merged cells of the table in scope. */
export const use = Scope.bindHook(useBase);

const useShownBase = ({ key, cellKeys }: CellsParams): string[] =>
  shownOf(use({ key }), cellKeys);

/** @returns the cells that show: all but the ones that a merged cell covers. */
export const useShown = Scope.bindHook(useShownBase);
