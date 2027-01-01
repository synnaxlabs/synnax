// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { panel, resource } from "@synnaxlabs/client";
import { Drift } from "@synnaxlabs/drift";
import { Panel, User } from "@synnaxlabs/pluto";
import { shallowEqual, useSelector, useStore } from "react-redux";

import {
  SLICE_NAME,
  type SliceState,
  type State,
  type StoreState,
  type WindowState,
  ZERO_STATE,
  ZERO_WINDOW_STATE,
} from "@/session/panel/slice";
import { Project } from "@/session/project";

const selectSliceState = (state: StoreState): SliceState => state[SLICE_NAME];

export interface ActiveWindow {
  key: string;
  state: WindowState;
}

/**
 * @returns the active Drift window's key and panel state, or null when no window is
 * active. Callers that only need the state, and can render a zero value, should use
 * {@link selectWindowState}.
 */
export const selectActiveWindow = (state: StoreState): ActiveWindow | null => {
  const key = Drift.selectWindowKey(state);
  if (key == null) return null;
  return { key, state: selectSliceState(state).windows[key] ?? ZERO_WINDOW_STATE };
};

/**
 * @returns the panel state for a Drift window, or the zero window state when the window
 * has no panel state yet.
 * @param windowKey - the key of the window. Defaults to the active window.
 */
const selectWindowState = (state: StoreState, windowKey?: string): WindowState => {
  if (windowKey == null) return selectActiveWindow(state)?.state ?? ZERO_WINDOW_STATE;
  return selectSliceState(state).windows[windowKey] ?? ZERO_WINDOW_STATE;
};

const selectState = (state: StoreState, key?: panel.Key): State => {
  const win = selectWindowState(state);
  key ??= win.selected;
  if (key == null) return ZERO_STATE;
  return win.panels[key] ?? ZERO_STATE;
};

/**
 * @returns a panel's selected tabs: one per leaf, most recently selected first. The
 * first key is the panel's focused tab. When key is omitted, the active window's
 * selected panel is used. Returns an empty array when the panel has no state.
 */
export const selectSelectedTabs = (
  state: StoreState,
  key?: panel.Key,
): panel.TabKey[] => selectState(state, key).selectedTabs;

/** @returns the active window's selected panel key, if any. */
export const selectSelected = (state: StoreState): panel.Key | undefined =>
  selectWindowState(state).selected;

/** @returns the strip's panel order, shared by every window. */
export const selectOrder = (state: StoreState): panel.Key[] => state[SLICE_NAME].order;

/** @returns the strip's panel order, as {@link selectOrder}. */
const useSelectOrder = (): panel.Key[] => useSelector(selectOrder);

/**
 * @returns the selected project's shared panels and the user's drafts, in the strip's
 * order. Every surface listing panels reads it, so the order the user set in the strip
 * is the order they see everywhere. Suspends until the panels resolve.
 */
export const useSelectOrderedKeys = (): panel.Key[] => {
  const { key: user } = User.use({});
  const keys = Panel.useKeysByProject({ project: Project.useSelectSelected(), user });
  return useSelectOrdered(keys);
};

/**
 * @returns the given panels in the strip's order, as {@link useSelectOrderedKeys}
 * lists them. A key the session has not reconciled yet lands at the end in the given
 * order.
 */
export const useSelectOrdered = (keys: panel.Key[]): panel.Key[] => {
  const order = useSelectOrder();
  // The sort is stable and every unknown key compares equal.
  const slots = new Map(order.map((key, index) => [key, index]));
  return [...keys].sort(
    (a, b) => (slots.get(a) ?? order.length) - (slots.get(b) ?? order.length),
  );
};

const NO_KEYS: panel.Key[] = [];

/**
 * @returns the selected project's shared panels and the user's drafts that hold a tab
 * of the resource, in no set order. Empty while they load, for a null resource, and
 * with no project selected. Never suspends.
 */
export const useKeysHolding = (resource: resource.ID | null): panel.Key[] => {
  const project = Project.useSelectOptionalSelected();
  const user = User.useResultKey({}).data;
  const { data } = Panel.useResultKeysByResource(
    resource == null || project == null || user == null
      ? null
      : { project, user, resource },
  );
  return data ?? NO_KEYS;
};

/**
 * @returns the panels the active window keeps mounted, most recently selected first.
 * The selected panel, when there is one, is always the first key. The stored set is
 * excluded from persistence, so on a cold start the selection is all there is.
 */
const selectMounted = (state: StoreState): panel.Key[] => {
  const { selected, mounted } = selectWindowState(state);
  if (selected == null || mounted[0] === selected) return mounted;
  return [selected, ...mounted.filter((key) => key !== selected)];
};

/** @returns the active window's mounted panels, as {@link selectMounted}. */
export const useSelectMounted = (): panel.Key[] =>
  useSelector(selectMounted, shallowEqual);

const selectFlashing = (state: StoreState): WindowState["flashing"] =>
  selectWindowState(state).flashing;

/** @returns the flash of a tab in the active window, if any. */
export const useSelectFlashing = (): WindowState["flashing"] =>
  useSelector(selectFlashing);

const selectMarked = (state: StoreState): resource.ID | undefined =>
  selectWindowState(state).marked;

/** @returns the resource whose tabs show a held mark in the active window, if any. */
export const useSelectMarked = (): resource.ID | undefined => useSelector(selectMarked);

const selectOverlaid = (state: StoreState): boolean =>
  selectWindowState(state).isOverlaid;

// An omitted key resolves to the selected panel itself, so the check reduces to
// whether any panel is selected.
const selectIsSelected = (state: StoreState, key?: panel.Key): boolean => {
  const { selected } = selectWindowState(state);
  return selected != null && (key == null || key === selected);
};

/**
 * @returns a panel's selected tabs, as {@link selectSelectedTabs}.
 * @param key - the panel to read. Defaults to the surrounding Panel scope, then to the
 * active window's selected panel.
 */
export const useSelectSelectedTabs = (key?: panel.Key): panel.TabKey[] => {
  const scoped = Panel.useOptionalKey(key);
  return useSelector((state: StoreState) => selectSelectedTabs(state, scoped));
};

/**
 * @returns true if the given tab is the overlaid tab on the active window: the window
 * is overlaid and the tab is the focused tab of the window's selected panel.
 * @param key - the panel to read. Defaults to the surrounding Panel scope, then to the
 * window's selected panel.
 * @param tabKey - the tab to check. Defaults to the surrounding Tab scope. Returns
 * false when no tab resolves.
 */
export const useSelectIsTabOverlaid = (
  key?: panel.Key,
  tabKey?: panel.TabKey,
): boolean => {
  const scoped = Panel.useOptionalKey(key);
  const resolvedTab = Panel.useOptionalTabKey(tabKey);
  return useSelector(
    (state: StoreState) =>
      selectOverlaid(state) && selectIsTabFocused(state, scoped, resolvedTab),
  );
};

/** @returns a getter for the active window's selected panel key, if any. */
export const useGetSelected = (): (() => panel.Key | undefined) => {
  const store = useStore<StoreState>();
  return () => selectSelected(store.getState());
};

/** @returns the active window's selected panel key, if any. */
export const useSelectSelected = (): panel.Key | undefined =>
  useSelector(selectSelected);

/**
 * @returns the focused tab of a panel: the first key of its exact selection, or
 * undefined when the panel has no tabs.
 * @param key - the panel to read. Defaults to the surrounding Panel scope, then to the
 * window's selected panel.
 */
export const useSelectFocusedTab = (key?: panel.Key): panel.TabKey | undefined =>
  useSelectSelectedTabs(key)[0];

/**
 * @returns a getter for the focused tab of a panel. The getter's key defaults to the
 * surrounding Panel scope, then to the window's selected panel, and returns undefined
 * when the panel has no tabs.
 */
export const useGetFocusedTab = (): ((key?: panel.Key) => panel.TabKey | undefined) => {
  const scoped = Panel.useOptionalKey();
  const store = useStore<StoreState>();
  return (key: panel.Key | undefined = scoped) =>
    selectSelectedTabs(store.getState(), key)[0];
};

// The tab predicates below resolve to one bit from far more volatile inputs: a panel's
// whole selection array and the window's overlaid flag. Each is computed inside a
// single selector so subscribers re-render when the answer flips, not whenever a
// sibling tab moves.
const selectIsTabFocused = (
  state: StoreState,
  key?: panel.Key,
  tabKey?: panel.TabKey,
): boolean =>
  tabKey != null &&
  selectIsSelected(state, key) &&
  selectSelectedTabs(state, key)[0] === tabKey;

/**
 * @returns true if the given tab is the focused tab of its panel and that panel is the
 * window's selected panel.
 * @param key - the panel to read. Defaults to the surrounding Panel scope, then to the
 * window's selected panel.
 * @param tabKey - the tab to check. Defaults to the surrounding Tab scope. Returns
 * false when no tab resolves.
 */
export const useSelectIsTabFocused = (
  key?: panel.Key,
  tabKey?: panel.TabKey,
): boolean => {
  const scoped = Panel.useOptionalKey(key);
  const resolvedTab = Panel.useOptionalTabKey(tabKey);
  return useSelector((state: StoreState) =>
    selectIsTabFocused(state, scoped, resolvedTab),
  );
};

/**
 * @returns a getter for whether a tab is the focused tab of its panel and that panel
 * is the window's selected panel. Both keys default to the surrounding Panel and Tab
 * scopes. Returns false when no tab resolves.
 */
export const useGetTabIsFocused = (): ((
  key?: panel.Key,
  tabKey?: panel.TabKey,
) => boolean) => {
  const store = useStore<StoreState>();
  const resolvedPanel = Panel.useOptionalKey();
  const resolvedTab = Panel.useOptionalTabKey();
  return (
    key: panel.Key | undefined = resolvedPanel,
    tabKey: panel.TabKey | undefined = resolvedTab,
  ) => selectIsTabFocused(store.getState(), key, tabKey);
};

/** The tabs that a window renders. */
export interface VisibleTabs {
  /** The window's selected panel. */
  panel: panel.Key;
  tabs: panel.TabKey[];
}

/**
 * @returns the tabs that a window renders: the selected tabs of its selected panel, or
 * only the focused one when the window is overlaid. Null when no panel is selected.
 * @param windowKey - the key of the window. Defaults to the active window.
 */
export const selectVisibleTabs = (
  state: StoreState,
  windowKey?: string,
): VisibleTabs | null => {
  const { selected, isOverlaid, panels } = selectWindowState(state, windowKey);
  if (selected == null) return null;
  const { selectedTabs } = panels[selected] ?? ZERO_STATE;
  return {
    panel: selected,
    tabs: isOverlaid ? selectedTabs.slice(0, 1) : selectedTabs,
  };
};

const selectIsTabVisible = (
  state: StoreState,
  key?: panel.Key,
  tabKey?: panel.TabKey,
): boolean => {
  const visible = selectVisibleTabs(state);
  if (tabKey == null || visible == null) return false;
  return (key == null || key === visible.panel) && visible.tabs.includes(tabKey);
};

/**
 * @returns true if the given tab is rendered: its panel is the window's selected
 * panel, and it is one of that panel's selected tabs, or the focused one when the
 * window is overlaid.
 * @param key - the panel to read. Defaults to the surrounding Panel scope, then to the
 * window's selected panel.
 * @param tabKey - the tab to check. Defaults to the surrounding Tab scope. Returns
 * false when no tab resolves.
 */
export const useSelectIsTabVisible = (
  key?: panel.Key,
  tabKey?: panel.TabKey,
): boolean => {
  const scoped = Panel.useOptionalKey(key);
  const resolvedTab = Panel.useOptionalTabKey(tabKey);
  return useSelector((state: StoreState) =>
    selectIsTabVisible(state, scoped, resolvedTab),
  );
};

/**
 * @returns true if the surface that holds the caller shows: its tab is visible, or it
 * is in no tab, as a modal and the project splash are.
 */
export const useSelectIsSurfaceVisible = (): boolean => {
  const inTab = Panel.useOptionalTabKey() != null;
  const visible = useSelectIsTabVisible();
  return visible || !inTab;
};
