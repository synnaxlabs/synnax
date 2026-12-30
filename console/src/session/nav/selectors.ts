// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Drift } from "@synnaxlabs/drift";
import { useSelector, useStore } from "react-redux";

import {
  type BottomState,
  type LeftState,
  type Page,
  SLICE_NAME,
  type SliceState,
  type StoreState,
  ZERO_WINDOW_STATE,
} from "@/session/nav/slice";

const selectSliceState = (state: StoreState): SliceState => state[SLICE_NAME];

const selectWindowState = (state: StoreState) => {
  const windowKey = Drift.selectWindowKey(state);
  if (windowKey == null) return ZERO_WINDOW_STATE;
  return selectSliceState(state).windows[windowKey] ?? ZERO_WINDOW_STATE;
};

const selectLeft = (state: StoreState): LeftState => selectWindowState(state).left;

export const useSelectLeft = (): LeftState => useSelector(selectLeft);

const selectLeftSelected = (state: StoreState): string | undefined =>
  selectLeft(state).selected;

export const useSelectLeftSelected = (): string | undefined =>
  useSelector(selectLeftSelected);

const selectBottom = (state: StoreState): BottomState =>
  selectWindowState(state).bottom;

export const useSelectBottom = (): BottomState => useSelector(selectBottom);

const selectBottomVisible = (state: StoreState): boolean => selectBottom(state).visible;

export const useSelectBottomVisible = (): boolean => useSelector(selectBottomVisible);

/** Returns the section that the page last showed in this window, if any. */
export const useSelectSection = (page: Page): string | undefined =>
  useSelector((state: StoreState) => selectWindowState(state)[page].section);

/** Returns the key of the item that the page's section should select, if any. */
export const useSelectItem = (page: Page): string | undefined =>
  useSelector((state: StoreState) => selectWindowState(state)[page].item);

/**
 * Returns a function that reads whether the page shows the section in this window, at
 * the item with the given key if any.
 */
export const useGetShowsSection = (
  page: Page,
): ((section: string, item?: string) => boolean) => {
  const store = useStore<StoreState>();
  return (section, item) => {
    const shown = selectWindowState(store.getState())[page];
    return shown.section === section && shown.item === item;
  };
};
