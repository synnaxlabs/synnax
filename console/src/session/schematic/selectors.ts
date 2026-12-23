// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import {
  Access,
  type Control,
  type Diagram,
  type Properties,
  Schematic,
} from "@synnaxlabs/pluto";
import type { control, record } from "@synnaxlabs/x";
import { useSelector, useStore } from "react-redux";

import {
  type LayersState,
  type LegendState,
  type Lens,
  SLICE_NAME,
  type SliceState,
  type State,
  type StoreState,
  type ToolbarState,
  type ToolbarTab,
  type Viewport,
  ZERO_STATE,
} from "@/session/schematic/slice";
import { Window } from "@/session/window";

const selectSliceState = (state: StoreState): SliceState => state[SLICE_NAME];

export interface KeyedSelectorParams extends record.Keyed<schematic.Key> {
  state: StoreState;
}

const createSelector = <R>(selector: (params: KeyedSelectorParams) => R) => {
  const useSelect = ({ key }: Omit<KeyedSelectorParams, "state">): R =>
    useSelector((state: StoreState) => selector({ state, key }));
  return Schematic.Scope.bindHook(useSelect);
};

const createGetter = <R>(selector: (params: KeyedSelectorParams) => R) => {
  const useGetter = (): ((args?: { key?: schematic.Key }) => R) => {
    const store = useStore<StoreState>();
    const scopeKey = Schematic.Scope.useOptional();
    return (args) =>
      selector({
        state: store.getState(),
        key: Schematic.Scope.require(args?.key ?? scopeKey),
      });
  };
  return useGetter;
};

const selectState = ({ state, key }: KeyedSelectorParams): State =>
  Window.selectDocument(state, selectSliceState(state), key) ?? ZERO_STATE;

export const useGet = createGetter(selectState);

const selectCopied = (state: StoreState): schematic.ElementConfig | null =>
  selectSliceState(state).copied;

/** @returns the config of the element whose properties were copied last, or null. */
export const useSelectCopied = (): schematic.ElementConfig | null =>
  useSelector(selectCopied);

const selectRecentSymbols = (state: StoreState): string[] =>
  selectSliceState(state).recentSymbols;

/** @returns the symbols placed last, in any schematic, newest first. */
export const useSelectRecentSymbols = (): string[] => useSelector(selectRecentSymbols);

/**
 * @returns a function that reads the config of the element whose properties were
 * copied last, or null, when it runs.
 */
export const useGetCopied = (): (() => schematic.ElementConfig | null) => {
  const store = useStore<StoreState>();
  return () => selectCopied(store.getState());
};

const selectSelected = (params: KeyedSelectorParams): string[] =>
  selectState(params).selected;

export const useSelectSelected = createSelector(selectSelected);

const selectControlStatus = (params: KeyedSelectorParams): Control.Status =>
  selectState(params).control.status;

export const useSelectControlStatus = createSelector(selectControlStatus);

const selectControlIsAcquired = (params: KeyedSelectorParams): boolean =>
  selectControlStatus(params) === "acquired";

export const useSelectControlIsAcquired = createSelector(selectControlIsAcquired);

const selectAuthority = (params: KeyedSelectorParams): control.Authority =>
  selectState(params).control.authority;

export const useSelectAuthority = createSelector(selectAuthority);

const selectToolbar = (params: KeyedSelectorParams): ToolbarState =>
  selectState(params).toolbar;

const selectActiveToolbarTab = (params: KeyedSelectorParams): ToolbarTab =>
  selectToolbar(params).selectedTab;

export const useSelectActiveToolbarTab = createSelector(selectActiveToolbarTab);

const selectChanging = (params: KeyedSelectorParams): boolean =>
  selectToolbar(params).changing;

export const useSelectChanging = createSelector(selectChanging);

const selectSelectedSymbolGroup = (params: KeyedSelectorParams): string =>
  selectToolbar(params).selectedSymbolGroup;

export const useSelectSelectedSymbolGroup = createSelector(selectSelectedSymbolGroup);

const selectSymbolSet = (params: KeyedSelectorParams): Schematic.Node.SymbolSet =>
  selectToolbar(params).symbolSet;

export const useSelectSymbolSet = createSelector(selectSymbolSet);

const selectPropertiesTab = (
  params: KeyedSelectorParams,
): Properties.TabKey | undefined => selectToolbar(params).propertiesTab;

export const useSelectPropertiesTab = createSelector(selectPropertiesTab);

const selectLegend = (params: KeyedSelectorParams): LegendState =>
  selectState(params).legend;

export const useSelectLegend = createSelector(selectLegend);

const selectLegendVisible = (params: KeyedSelectorParams): boolean =>
  selectState(params).legend.visible;

export const useSelectLegendVisible = createSelector(selectLegendVisible);

export const selectEditable = (params: KeyedSelectorParams): boolean =>
  selectState(params).editable;

const useSelectEditableBase = createSelector(selectEditable);

const selectFitViewOnResize = (params: KeyedSelectorParams): boolean =>
  selectState(params).fitViewOnResize;

export const useSelectFitViewOnResize = createSelector(selectFitViewOnResize);

const selectTooltipsDisabled = (params: KeyedSelectorParams): boolean =>
  selectState(params).tooltipsDisabled;

export const useSelectTooltipsDisabled = createSelector(selectTooltipsDisabled);

const selectLens = (params: KeyedSelectorParams): Lens => selectState(params).lens;

export const useSelectLens = createSelector(selectLens);

const selectSnap = (params: KeyedSelectorParams): Diagram.snap.State =>
  selectState(params).snap;

export const useSelectSnap = createSelector(selectSnap);

const selectLayers = (params: KeyedSelectorParams): LayersState =>
  selectState(params).layers;

export const useSelectLayers = createSelector(selectLayers);

export const selectViewport = (params: KeyedSelectorParams): Viewport =>
  selectState(params).viewport;

export const useSelectViewport = createSelector(selectViewport);
export const useGetViewport = createGetter(selectViewport);

export interface UseSelectEditableReturn {
  isCurrentlyEditable: boolean;
  canEdit: boolean;
}

export const useSelectEditable = (args?: {
  key?: schematic.Key;
}): UseSelectEditableReturn => {
  const key = Schematic.useKey(args?.key);
  const hasUpdatePermission = Access.useUpdateGranted(schematic.resourceID(key));
  const editable = useSelectEditableBase(args);
  const isCurrentlyEditable = hasUpdatePermission && editable;
  return { canEdit: hasUpdatePermission, isCurrentlyEditable };
};
