// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import { type Properties, Table } from "@synnaxlabs/pluto";
import type { record } from "@synnaxlabs/x";
import { useSelector, useStore } from "react-redux";

import {
  type CopiedCell,
  type Position,
  SLICE_NAME,
  type SliceState,
  type State,
  type StoreState,
  type ToolbarTab,
  ZERO_STATE,
} from "@/session/table/slice";
import { Window } from "@/session/window";

const selectSliceState = (state: StoreState): SliceState => state[SLICE_NAME];

export interface KeyedSelectorParams extends record.Keyed<table.Key> {
  state: StoreState;
}

const createSelector = <R>(selector: (params: KeyedSelectorParams) => R) => {
  const useSelect = ({ key }: Omit<KeyedSelectorParams, "state">): R =>
    useSelector((state: StoreState) => selector({ state, key }));
  return Table.Scope.bindHook(useSelect);
};

const selectState = ({ state, key }: KeyedSelectorParams): State =>
  Window.selectDocument(state, selectSliceState(state), key) ?? ZERO_STATE;

const selectEditable = (params: KeyedSelectorParams): boolean =>
  selectState(params).editable;

export const useSelectEditable = createSelector(selectEditable);

const selectIndicatorsVisible = (params: KeyedSelectorParams): boolean =>
  selectState(params).indicatorsVisible;

export const useSelectIndicatorsVisible = createSelector(selectIndicatorsVisible);

const selectPosition = (params: KeyedSelectorParams): Position =>
  selectState(params).position;

export const useSelectPosition = createSelector(selectPosition);

const selectToolbarTab = (params: KeyedSelectorParams): ToolbarTab =>
  selectState(params).toolbarTab;

export const useSelectToolbarTab = createSelector(selectToolbarTab);

// A table has no cell to add, so with cells selected a click on a type can only change
// them.
const selectChanging = (params: KeyedSelectorParams): boolean => {
  const { toolbarTab, selectedCells } = selectState(params);
  return toolbarTab === "cells" && selectedCells.length > 0;
};

/** @returns whether a click on a cell type changes the selected cells to it. */
export const useSelectChanging = createSelector(selectChanging);

const selectPropertiesTab = (
  params: KeyedSelectorParams,
): Properties.TabKey | undefined => selectState(params).propertiesTab;

export const useSelectPropertiesTab = createSelector(selectPropertiesTab);

const selectControlIsAcquired = (params: KeyedSelectorParams): boolean =>
  selectState(params).controlStatus === "acquired";

export const useSelectControlIsAcquired = createSelector(selectControlIsAcquired);

const selectSelectedCellKeys = (params: KeyedSelectorParams): string[] =>
  selectState(params).selectedCells;

export const useSelectSelectedCellKeys = createSelector(selectSelectedCellKeys);

const selectCopied = (state: StoreState): CopiedCell[][] | null =>
  selectSliceState(state).copied;

/** @returns the cells whose properties were copied last, by row, or null. */
export const useSelectCopied = (): CopiedCell[][] | null => useSelector(selectCopied);

/**
 * @returns a function that reads the cells whose properties were copied last, by row,
 * or null, when it runs.
 */
export const useGetCopied = (): (() => CopiedCell[][] | null) => {
  const store = useStore<StoreState>();
  return () => selectCopied(store.getState());
};
