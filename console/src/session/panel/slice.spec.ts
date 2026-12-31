// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { combineReducers } from "@reduxjs/toolkit";
import type { panel, resource } from "@synnaxlabs/client";
import { Drift } from "@synnaxlabs/drift";
import { deep, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Panel } from "@/session/panel";
import { createMinimalStore } from "@/testutil";

const rootReducer = combineReducers({
  [Panel.SLICE_NAME]: Panel.reducer,
  [Drift.SLICE_NAME]: Drift.reducer,
});

type TestState = ReturnType<typeof rootReducer>;

const createStore = () =>
  createMinimalStore({
    reducer: rootReducer,
    middleware: (getDefault) => getDefault().concat(Panel.MIDDLEWARE),
  });

// run dispatches the actions through a store wired with the inject-key middleware, so
// actions without an explicit windowKey resolve to the active window. State is read
// back through the public selectors, exercising the slice, middleware, and selectors
// together.
const run = (...actions: Panel.Action[]): TestState => {
  const store = createStore();
  actions.forEach((action) => store.dispatch(action));
  return store.getState();
};

const activeWindow = (state: TestState): Panel.WindowState => {
  const win = Panel.selectActiveWindow(state)?.state;
  if (win == null) throw new Error("no active window");
  return win;
};

const mounted = (state: TestState): panel.Key[] => activeWindow(state).mounted;

const overlaid = (state: TestState): boolean => activeWindow(state).isOverlaid;

const flashing = (state: TestState) => activeWindow(state).flashing;

const marked = (state: TestState) => activeWindow(state).marked;

const PANEL = uuid.create();
const OTHER_PANEL = uuid.create();
const TAB = uuid.create();
const OTHER_TAB = uuid.create();
const PLOT: resource.ID = { type: "lineplot", key: uuid.create() };
const OTHER_PLOT: resource.ID = { type: "lineplot", key: uuid.create() };

describe("Panel Slice", () => {
  describe("schemas", () => {
    it("should default the slice state to no windows and an empty order", () => {
      const zero = { version: 0, order: [], windows: {} };
      expect(Panel.sliceStateZ.parse({})).toEqual(zero);
      expect(Panel.ZERO_SLICE_STATE).toEqual(zero);
    });

    it("should default a window to no selection, no panels, and nothing mounted", () => {
      expect(Panel.ZERO_WINDOW_STATE).toEqual({
        selected: undefined,
        isOverlaid: false,
        panels: {},
        mounted: [],
      });
    });

    it("should default a panel to no selected tabs", () => {
      expect(Panel.ZERO_STATE).toEqual({ selectedTabs: [] });
    });
  });

  describe("select", () => {
    it("should set the selected panel for the active window", () => {
      const state = run(Panel.select({ key: PANEL }));
      expect(Panel.selectSelected(state)).toEqual(PANEL);
    });
  });

  describe("clearSelected", () => {
    it("should clear the selected panel", () => {
      const state = run(Panel.select({ key: PANEL }), Panel.clearSelected({}));
      expect(Panel.selectSelected(state)).toBeUndefined();
    });

    // The window shows the empty state, but the panels it already warmed stay
    // mounted so selecting one again is still instant.
    it("should leave the mounted set intact", () => {
      const state = run(Panel.select({ key: PANEL }), Panel.clearSelected({}));
      expect(mounted(state)).toEqual([PANEL]);
    });
  });

  describe("mounted", () => {
    // Six panels, one more than the cap, so the tail eviction is observable.
    const KEYS = Array.from({ length: 6 }, () => uuid.create());
    const selectAll = (...keys: panel.Key[]): TestState =>
      run(...keys.map((key) => Panel.select({ key })));

    it("should record selected panels most recently selected first", () => {
      const state = selectAll(KEYS[0], KEYS[1], KEYS[2]);
      expect(mounted(state)).toEqual([KEYS[2], KEYS[1], KEYS[0]]);
    });

    it("should keep a hydrated selection mounted once the window leaves it", () => {
      let hydrated = run(Panel.select({ key: KEYS[0] }));
      Panel.PERSIST_EXCLUDE.forEach(
        (exclude) => (hydrated = exclude(deep.copy(hydrated))),
      );
      const store = createMinimalStore({
        reducer: rootReducer,
        preloadedState: { [Panel.SLICE_NAME]: hydrated[Panel.SLICE_NAME] },
        middleware: (getDefault) => getDefault().concat(Panel.MIDDLEWARE),
      });
      store.dispatch(Panel.select({ key: KEYS[1] }));
      expect(mounted(store.getState())).toEqual([KEYS[1], KEYS[0]]);
    });

    it("should move a reselected panel back to the front without duplicating it", () => {
      const state = selectAll(KEYS[0], KEYS[1], KEYS[0]);
      expect(mounted(state)).toEqual([KEYS[0], KEYS[1]]);
    });

    it("should evict the least recently selected panel past the cap", () => {
      const keys = mounted(selectAll(...KEYS));
      expect(keys).toHaveLength(5);
      expect(keys[0]).toEqual(KEYS[5]);
      expect(keys).not.toContain(KEYS[0]);
    });

    // The selected panel is the head, so the cap can never evict what the window
    // is currently showing out from under it.
    it("should keep the selected panel mounted at the cap", () => {
      const state = selectAll(...KEYS);
      const selected = Panel.selectSelected(state);
      expect(selected).toEqual(KEYS[5]);
      expect(mounted(state)[0]).toEqual(selected);
    });

    it("should track each window's mounted panels separately", () => {
      const state = run(
        Panel.select({ key: KEYS[0] }),
        Panel.select({ windowKey: "other", key: KEYS[1] }),
      );
      expect(mounted(state)).toEqual([KEYS[0]]);
      expect(state[Panel.SLICE_NAME].windows.other.mounted).toEqual([KEYS[1]]);
    });

    it("should drop a removed panel from every window's mounted set", () => {
      const state = run(
        Panel.select({ key: KEYS[0] }),
        Panel.select({ windowKey: "other", key: KEYS[0] }),
        Panel.remove({ keys: KEYS[0] }),
      );
      expect(mounted(state)).toEqual([]);
      expect(state[Panel.SLICE_NAME].windows.other.mounted).toEqual([]);
    });

    // Panels enter the mounted set on selection, so the fallback is the most
    // recently used survivor rather than the earliest one the window visited.
    it("should fall back to the most recently used panel when the selected one is removed", () => {
      const state = run(
        Panel.select({ key: KEYS[0] }),
        Panel.select({ key: KEYS[1] }),
        Panel.select({ key: KEYS[2] }),
        Panel.remove({ keys: KEYS[2] }),
      );
      expect(Panel.selectSelected(state)).toEqual(KEYS[1]);
      expect(mounted(state)).toEqual([KEYS[1], KEYS[0]]);
    });
  });

  describe("startOverlaying / stopOverlaying", () => {
    it("should set then clear the active window's overlaid flag", () => {
      expect(overlaid(run(Panel.startOverlaying({})))).toBe(true);
      expect(overlaid(run(Panel.startOverlaying({}), Panel.stopOverlaying({})))).toBe(
        false,
      );
    });

    it("should leave the panel's selection untouched", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.startOverlaying({}),
      );
      expect(overlaid(state)).toBe(true);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([TAB]);
    });
  });

  describe("selectTab", () => {
    it("should prepend the tab to the panel's selected tabs", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([TAB]);
    });

    it("should move an already-selected tab to the front in MRU order", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([TAB, OTHER_TAB]);
    });

    it("should evict sibling tabs of the same leaf when one is selected", () => {
      const state = run(
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: TAB,
          otherTabKeys: [TAB, OTHER_TAB],
        }),
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [TAB, OTHER_TAB],
        }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([OTHER_TAB]);
    });

    it("should store a panel's selected tabs without touching other panels", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([TAB]);
      expect(Panel.selectSelectedTabs(state, OTHER_PANEL)).toEqual([]);
    });

    it("should scope panel state to the target window", () => {
      const state = run(
        Panel.internalSelectTab({
          windowKey: "other",
          key: PANEL,
          tabKey: TAB,
          otherTabKeys: [TAB],
        }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([]);
      expect(state[Panel.SLICE_NAME].windows.other.panels[PANEL].selectedTabs).toEqual([
        TAB,
      ]);
    });

    it("should leave a no-op re-selection referentially unchanged", () => {
      const store = createMinimalStore({
        reducer: rootReducer,
        middleware: (getDefault) => getDefault().concat(Panel.MIDDLEWARE),
      });
      store.dispatch(
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: TAB,
          otherTabKeys: [TAB, OTHER_TAB],
        }),
      );
      const before = store.getState()[Panel.SLICE_NAME];
      store.dispatch(
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: TAB,
          otherTabKeys: [TAB, OTHER_TAB],
        }),
      );
      expect(store.getState()[Panel.SLICE_NAME]).toBe(before);
    });

    // selectTab must create the panel's state on first touch rather than no-op
    // against a missing panel.
    it("should lazily create panel state for a not-yet-seen panel", () => {
      const state = run(
        Panel.internalSelectTab({ key: OTHER_PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      );
      expect(Panel.selectSelectedTabs(state, OTHER_PANEL)).toEqual([TAB]);
    });

    // The mosaic dispatches a select on every click inside a focused tab. A new state
    // identity re-renders mid-click and reverts controlled checkbox toggles.
    it("should keep state identity when the tab is already at the front", () => {
      const store = createStore();
      const reselect = () =>
        store.dispatch(
          Panel.internalSelectTab({
            key: PANEL,
            tabKey: TAB,
            otherTabKeys: [TAB, OTHER_TAB],
          }),
        );
      reselect();
      const before = store.getState()[Panel.SLICE_NAME];
      reselect();
      expect(store.getState()[Panel.SLICE_NAME]).toBe(before);
    });
  });

  describe("flashTab / endFlash", () => {
    const selectTab = (tabKey: panel.TabKey) =>
      Panel.internalSelectTab({ key: PANEL, tabKey, otherTabKeys: [TAB, OTHER_TAB] });
    const FOCUSED = [Panel.select({ key: PANEL }), selectTab(TAB)];
    const FLASHING = [...FOCUSED, Panel.flashTab({ tabKey: TAB })];

    it("should flash the tab in the active window alone", () => {
      const state = run(...FLASHING, Panel.select({ windowKey: "other", key: PANEL }));
      expect(flashing(state)?.tabKey).toEqual(TAB);
      expect(state[Panel.SLICE_NAME].windows.other.flashing).toBeUndefined();
    });

    it("should start a new flash when the tab that flashes flashes again", () => {
      const again = flashing(run(...FLASHING, Panel.flashTab({ tabKey: TAB })));
      expect(again?.tabKey).toEqual(TAB);
      expect(again?.count).not.toEqual(flashing(run(...FLASHING))?.count);
    });

    it("should end the flash", () => {
      expect(flashing(run(...FLASHING, Panel.endFlash({})))).toBeUndefined();
    });

    // A flash cut short would otherwise start again when its tab comes back.
    it.each<[string, Panel.Action]>([
      ["another tab is selected", selectTab(OTHER_TAB)],
      ["another panel is selected", Panel.select({ key: OTHER_PANEL })],
      [
        "its tab is closed",
        Panel.reconcileSelection({ key: PANEL, leaves: [[OTHER_TAB]] }),
      ],
    ])("should end the flash when %s", (_, action) => {
      expect(flashing(run(...FLASHING, action))).toBeUndefined();
    });

    it.each<[string, Panel.Action]>([
      ["tab", selectTab(TAB)],
      ["panel", Panel.select({ key: PANEL })],
    ])("should keep the flash when the %s in focus is selected again", (_, action) => {
      expect(flashing(run(...FLASHING, action))?.tabKey).toEqual(TAB);
    });
  });

  describe("mark / clearMarked", () => {
    it("should mark the resource in the active window alone", () => {
      const state = run(
        Panel.select({ windowKey: "other", key: PANEL }),
        Panel.mark({ id: PLOT }),
      );
      expect(marked(state)).toEqual(PLOT);
      expect(state[Panel.SLICE_NAME].windows.other.marked).toBeUndefined();
    });

    it("should replace the mark of another resource", () => {
      expect(
        marked(run(Panel.mark({ id: PLOT }), Panel.mark({ id: OTHER_PLOT }))),
      ).toEqual(OTHER_PLOT);
    });

    it("should clear its own mark", () => {
      expect(
        marked(run(Panel.mark({ id: PLOT }), Panel.clearMarked({ id: PLOT }))),
      ).toBeUndefined();
    });

    // The pointer can enter the next item before it leaves the last one.
    it("should keep the mark when another resource clears", () => {
      const state = run(
        Panel.mark({ id: PLOT }),
        Panel.mark({ id: OTHER_PLOT }),
        Panel.clearMarked({ id: PLOT }),
      );
      expect(marked(state)).toEqual(OTHER_PLOT);
    });

    it("should match the resource by its value, not its object", () => {
      const state = run(
        Panel.mark({ id: PLOT }),
        Panel.clearMarked({ id: { ...PLOT } }),
      );
      expect(marked(state)).toBeUndefined();
    });

    it.each<[string, Panel.Action]>([
      ["another panel is selected", Panel.select({ key: OTHER_PANEL })],
      [
        "a tab is selected",
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      ],
      ["a tab flashes", Panel.flashTab({ tabKey: TAB })],
    ])("should keep the mark when %s", (_, action) => {
      const state = run(Panel.select({ key: PANEL }), Panel.mark({ id: PLOT }), action);
      expect(marked(state)).toEqual(PLOT);
    });
  });

  describe("reconcileSelection", () => {
    const THIRD_TAB = uuid.create();

    it("should keep only the most recent selected tab per leaf", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.reconcileSelection({ key: PANEL, leaves: [[TAB, OTHER_TAB]] }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([OTHER_TAB]);
    });

    // With no row to place the dropped key in, the leaf falls back to the tab the
    // mosaic already shows while the selection is unresolved: its first.
    it("should drop keys no longer in the tree and fill empty leaves with their first tab", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.reconcileSelection({ key: PANEL, leaves: [[OTHER_TAB, THIRD_TAB]] }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([OTHER_TAB]);
    });

    it("should keep one recency-ordered tab per leaf across a split", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.reconcileSelection({ key: PANEL, leaves: [[OTHER_TAB], [TAB]] }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([OTHER_TAB, TAB]);
    });

    it("should populate a fresh panel with one tab per leaf", () => {
      const state = run(
        Panel.reconcileSelection({
          key: PANEL,
          leaves: [[TAB, OTHER_TAB], [THIRD_TAB]],
        }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([TAB, THIRD_TAB]);
    });

    // Closing a tab with the X or the context menu removes it from the panel document
    // and nothing else, so the overlay has to end here rather than at the close site.
    it("should exit the overlay when the focused tab leaves the tree", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.startOverlaying({}),
        Panel.reconcileSelection({ key: PANEL, leaves: [[OTHER_TAB]] }),
      );
      expect(overlaid(state)).toBe(false);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([OTHER_TAB]);
    });

    // A window left flagged overlaid with no tabs opens the next tab it creates
    // straight into focus mode.
    it("should exit the overlay when the panel's last tab leaves the tree", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.startOverlaying({}),
        Panel.reconcileSelection({ key: PANEL, leaves: [[]] }),
      );
      expect(overlaid(state)).toBe(false);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([]);
    });

    it("should keep the overlay when the focused tab survives", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.startOverlaying({}),
        Panel.reconcileSelection({ key: PANEL, leaves: [[TAB, OTHER_TAB]] }),
      );
      expect(overlaid(state)).toBe(true);
    });

    it("should keep the overlay when an unselected panel loses its focused tab", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({
          key: OTHER_PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.startOverlaying({}),
        Panel.reconcileSelection({ key: OTHER_PANEL, leaves: [[]] }),
      );
      expect(overlaid(state)).toBe(true);
    });

    it("should target the window named in the payload", () => {
      const state = run(
        Panel.internalSelectTab({
          windowKey: "other",
          key: PANEL,
          tabKey: TAB,
          otherTabKeys: [TAB],
        }),
        Panel.reconcileSelection({
          windowKey: "other",
          key: PANEL,
          leaves: [[OTHER_TAB]],
        }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([]);
      expect(state[Panel.SLICE_NAME].windows.other.panels[PANEL].selectedTabs).toEqual([
        OTHER_TAB,
      ]);
    });

    // Cross-window echoes of the action re-apply against already-converged state, so
    // an in-invariant selection must not churn its reference.
    it("should leave a consistent selection referentially unchanged", () => {
      const store = createMinimalStore({
        reducer: rootReducer,
        middleware: (getDefault) => getDefault().concat(Panel.MIDDLEWARE),
      });
      store.dispatch(
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      );
      const before = store.getState()[Panel.SLICE_NAME];
      store.dispatch(Panel.reconcileSelection({ key: PANEL, leaves: [[TAB]] }));
      expect(store.getState()[Panel.SLICE_NAME]).toBe(before);
    });
  });

  // The neighbor rule every tab strip follows: the tab beside the closed one takes
  // its place, so closing several in a row needs no re-aiming.
  describe("reconcileSelection closed tabs", () => {
    const TABS = Array.from({ length: 4 }, () => uuid.create());
    const [A, B, C, D] = TABS;

    // The row is what the reconcile before the close saw, exactly as the
    // synchronizer supplies it.
    const close = (
      selected: panel.TabKey,
      previous: panel.TabKey[][],
      leaves: panel.TabKey[][],
    ): TestState =>
      run(
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: selected,
          otherTabKeys: previous.flat(),
        }),
        Panel.reconcileSelection({ key: PANEL, leaves, previous }),
      );

    it("should select the tab to the right of the closed one", () => {
      const state = close(B, [[A, B, C, D]], [[A, C, D]]);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([C]);
    });

    it("should select the tab to the left when the closed tab was last", () => {
      const state = close(C, [[A, B, C]], [[A, B]]);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([B]);
    });

    it("should skip tabs closed in the same change", () => {
      const state = close(B, [[A, B, C, D]], [[A, D]]);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([D]);
    });

    // Focus follows the replacement: the head of the list is the focused tab, so a
    // closed tab's neighbor inherits its place in the recency order.
    it("should focus the replacement when the focused tab is closed", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: C, otherTabKeys: [C, D] }),
        Panel.internalSelectTab({ key: PANEL, tabKey: A, otherTabKeys: [A, B] }),
        Panel.reconcileSelection({
          key: PANEL,
          leaves: [[B], [C, D]],
          previous: [
            [A, B],
            [C, D],
          ],
        }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([B, C]);
    });

    // Its leaf is gone, so there is no neighbor to inherit the place; the surviving
    // leaves keep their own selections.
    it("should drop the entry when the closed tab was alone in its leaf", () => {
      const state = run(
        Panel.internalSelectTab({ key: PANEL, tabKey: C, otherTabKeys: [C, D] }),
        Panel.internalSelectTab({ key: PANEL, tabKey: A, otherTabKeys: [A] }),
        Panel.reconcileSelection({
          key: PANEL,
          leaves: [[C, D]],
          previous: [[A], [C, D]],
        }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([C]);
    });

    it("should fall back to the first tab when the closed tab's row is unknown", () => {
      const state = close(B, [], [[A, C]]);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([A]);
    });
  });

  // A tab dragged into another leaf leaves the same hole a close does, so the leaf
  // it came from answers the same way.
  describe("reconcileSelection dragged tabs", () => {
    const TABS = Array.from({ length: 4 }, () => uuid.create());
    const [A, B, C, D] = TABS;

    // Leaves [A, B, C] and [D]; the dropped tab is selected by the mosaic's drop
    // handler, then the tree change arrives.
    const drag = (dragged: panel.TabKey, selected: panel.TabKey): TestState =>
      run(
        Panel.internalSelectTab({ key: PANEL, tabKey: D, otherTabKeys: [D] }),
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: selected,
          otherTabKeys: [A, B, C],
        }),
        Panel.internalSelectTab({
          key: PANEL,
          tabKey: dragged,
          otherTabKeys: [D, dragged],
        }),
        Panel.reconcileSelection({
          key: PANEL,
          leaves: [[A, B, C].filter((tab) => tab !== dragged), [D, dragged]],
          previous: [[A, B, C], [D]],
        }),
      );

    it("should show the dragged tab where it landed", () => {
      expect(Panel.selectSelectedTabs(drag(B, B), PANEL)[0]).toEqual(B);
    });

    it("should show the tab beside the one dragged out", () => {
      expect(Panel.selectSelectedTabs(drag(B, B), PANEL)).toEqual([B, C]);
    });

    // Dragging a tab the leaf was not showing takes nothing from it.
    it("should leave the leaf alone when an unshown tab is dragged out", () => {
      expect(Panel.selectSelectedTabs(drag(C, A), PANEL)).toEqual([C, A]);
    });
  });

  describe("remove", () => {
    it("should drop a panel's per-panel state", () => {
      const state = run(
        Panel.internalSelectTab({
          key: OTHER_PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.remove({ keys: PANEL }),
      );
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([]);
      expect(Panel.selectSelectedTabs(state, OTHER_PANEL)).toEqual([OTHER_TAB]);
    });

    it("should clear the selection when the last panel is removed", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.remove({ keys: PANEL }),
      );
      expect(Panel.selectSelected(state)).toBeUndefined();
    });

    it("should exit the overlay when the selected panel is removed", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.startOverlaying({}),
        Panel.remove({ keys: PANEL }),
      );
      expect(overlaid(state)).toBe(false);
    });

    it("should fall back to another panel when the selected one is removed", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.internalSelectTab({
          key: OTHER_PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.remove({ keys: PANEL }),
      );
      expect(Panel.selectSelected(state)).toEqual(OTHER_PANEL);
      expect(Panel.selectSelectedTabs(state, OTHER_PANEL)).toEqual([OTHER_TAB]);
    });

    // A selected panel has no per-panel entry until a tab is selected in it, so
    // removing the last stored entry must not clear an unrelated selection.
    it("should retain the selection when a different panel is removed", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({
          key: OTHER_PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.remove({ keys: OTHER_PANEL }),
      );
      expect(Panel.selectSelected(state)).toEqual(PANEL);
    });

    it("should drop the panel's state and selection in every window", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.internalSelectTab({
          windowKey: "other",
          key: PANEL,
          tabKey: TAB,
          otherTabKeys: [TAB],
        }),
        Panel.remove({ keys: PANEL }),
      );
      expect(Panel.selectSelected(state)).toBeUndefined();
      Object.values(state[Panel.SLICE_NAME].windows).forEach((win) => {
        expect(win.panels[PANEL]).toBeUndefined();
      });
    });

    it("should prune the removed panels from the strip order", () => {
      const state = run(
        Panel.reconcileOrder({
          panels: [
            { key: PANEL, name: "Alpha" },
            { key: OTHER_PANEL, name: "Bravo" },
          ],
        }),
        Panel.remove({ keys: PANEL }),
      );
      expect(Panel.selectOrder(state)).toEqual([OTHER_PANEL]);
    });

    // The strip lays panels out in a row, so a deleted panel hands the window to the
    // panel beside it rather than to the one it happened to visit last.
    describe("order", () => {
      const ROW = Array.from({ length: 4 }, () => uuid.create());
      const [FIRST, SECOND, THIRD, FOURTH] = ROW;
      // Names sorted in ROW order, so the reconciled order is ROW itself.
      const seedRow = Panel.reconcileOrder({
        panels: ROW.map((key, index) => ({ key, name: `panel-${index}` })),
      });

      const deleteFrom = (selected: panel.Key, ...keys: panel.Key[]): TestState =>
        run(seedRow, Panel.select({ key: selected }), Panel.remove({ keys }));

      it("should select the panel to the right of the deleted one", () => {
        expect(Panel.selectSelected(deleteFrom(SECOND, SECOND))).toEqual(THIRD);
      });

      it("should select the panel to the left when the deleted one was last", () => {
        expect(Panel.selectSelected(deleteFrom(FOURTH, FOURTH))).toEqual(THIRD);
      });

      it("should skip panels deleted in the same change", () => {
        expect(Panel.selectSelected(deleteFrom(SECOND, SECOND, THIRD))).toEqual(FOURTH);
      });

      it("should take the neighbor over the most recently used panel", () => {
        const state = run(
          seedRow,
          Panel.select({ key: FOURTH }),
          Panel.select({ key: FIRST }),
          Panel.remove({ keys: FIRST }),
        );
        expect(Panel.selectSelected(state)).toEqual(SECOND);
      });

      it("should leave a window whose selection survives alone", () => {
        expect(Panel.selectSelected(deleteFrom(FIRST, SECOND))).toEqual(FIRST);
      });
    });

    it("should leave other panels and their selections untouched", () => {
      const state = run(
        Panel.select({ key: OTHER_PANEL }),
        Panel.internalSelectTab({
          key: OTHER_PANEL,
          tabKey: OTHER_TAB,
          otherTabKeys: [OTHER_TAB],
        }),
        Panel.internalSelectTab({
          windowKey: "other",
          key: PANEL,
          tabKey: TAB,
          otherTabKeys: [TAB],
        }),
        Panel.remove({ keys: [PANEL] }),
      );
      expect(Panel.selectSelected(state)).toEqual(OTHER_PANEL);
      expect(Panel.selectSelectedTabs(state, OTHER_PANEL)).toEqual([OTHER_TAB]);
      expect(state[Panel.SLICE_NAME].windows.other.panels[PANEL]).toBeUndefined();
    });
  });

  describe("PERSIST_EXCLUDE", () => {
    // The persist driver purges a copy of the store state, never the frozen state
    // itself, so the copy is part of the call contract being exercised here.
    const purge = (...actions: Panel.Action[]): TestState => {
      let state = deep.copy(run(...actions));
      Panel.PERSIST_EXCLUDE.forEach((exclude) => (state = exclude(state)));
      return state;
    };

    // A project swap hydrates the stored slice wholesale, so clearing the mounted
    // set on write is what stops one project's panels staying mounted into the next.
    // The stored field is what the assertion reads: useSelectMounted answers for the
    // hydrated window, where the selection alone puts a panel back on screen.
    it("should clear every window's mounted panels", () => {
      const { windows } = purge(
        Panel.select({ key: PANEL }),
        Panel.select({ windowKey: "other", key: OTHER_PANEL }),
      )[Panel.SLICE_NAME];
      Object.values(windows).forEach((win) => expect(win.mounted).toEqual([]));
      expect(Object.keys(windows)).toHaveLength(2);
    });

    // The next write is compared with the stored JSON, which holds no undefined key.
    it("should drop a flash and its key", () => {
      const slice = purge(
        Panel.flashTab({ tabKey: TAB }),
        Panel.flashTab({ windowKey: "other", tabKey: TAB }),
      )[Panel.SLICE_NAME];
      expect(Object.values(slice.windows).map((win) => win.flashing)).toEqual([
        undefined,
        undefined,
      ]);
      expect(deep.equal(slice, JSON.parse(JSON.stringify(slice)))).toBe(true);
    });

    it("should drop a mark and its key", () => {
      const slice = purge(Panel.mark({ id: PLOT }))[Panel.SLICE_NAME];
      expect(Object.values(slice.windows).map((win) => win.marked)).toEqual([
        undefined,
      ]);
      expect(deep.equal(slice, JSON.parse(JSON.stringify(slice)))).toBe(true);
    });

    it("should leave the selection and per-panel tab state persisted", () => {
      const state = purge(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      );
      expect(Panel.selectSelected(state)).toEqual(PANEL);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([TAB]);
    });
  });

  describe("reset", () => {
    it("should drop every window's panel session state", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
        Panel.startOverlaying({}),
        Panel.reset(),
      );
      expect(state[Panel.SLICE_NAME]).toEqual(Panel.ZERO_SLICE_STATE);
    });
  });

  describe("selectSelected", () => {
    // Selecting a panel and selecting a tab within it stay independent.
    it("should return the selected panel, not the panel's tabs", () => {
      const state = run(
        Panel.select({ key: PANEL }),
        Panel.internalSelectTab({ key: PANEL, tabKey: TAB, otherTabKeys: [TAB] }),
      );
      expect(Panel.selectSelected(state)).toEqual(PANEL);
      expect(Panel.selectSelectedTabs(state, PANEL)).toEqual([TAB]);
    });
  });

  describe("reconcileOrder", () => {
    const [A, B, C] = Array.from({ length: 3 }, () => uuid.create());

    it("should materialize the order name-sorted on first sight", () => {
      const state = run(
        Panel.reconcileOrder({
          panels: [
            { key: A, name: "Panel 10" },
            { key: B, name: "Panel 2" },
            { key: C, name: "Avionics" },
          ],
        }),
      );
      expect(Panel.selectOrder(state)).toEqual([C, B, A]);
    });

    it("should append new panels name-sorted without moving existing ones", () => {
      const state = run(
        Panel.reconcileOrder({ panels: [{ key: B, name: "Zulu" }] }),
        Panel.reconcileOrder({
          panels: [
            { key: B, name: "Zulu" },
            { key: C, name: "Bravo" },
            { key: A, name: "Alpha" },
          ],
        }),
      );
      expect(Panel.selectOrder(state)).toEqual([B, A, C]);
    });

    it("should prune panels missing from the membership", () => {
      const state = run(
        Panel.reconcileOrder({
          panels: [
            { key: A, name: "Alpha" },
            { key: B, name: "Bravo" },
          ],
        }),
        Panel.reconcileOrder({ panels: [{ key: B, name: "Bravo" }] }),
      );
      expect(Panel.selectOrder(state)).toEqual([B]);
    });

    it("should never move an existing panel on a rename", () => {
      const state = run(
        Panel.reconcileOrder({
          panels: [
            { key: A, name: "Alpha" },
            { key: B, name: "Bravo" },
          ],
        }),
        Panel.reconcileOrder({
          panels: [
            { key: A, name: "Zulu" },
            { key: B, name: "Bravo" },
          ],
        }),
      );
      expect(Panel.selectOrder(state)).toEqual([A, B]);
    });

    // Cross-window echoes re-apply against converged state, so an in-invariant
    // membership must not churn the slice's reference.
    it("should leave a converged order referentially unchanged", () => {
      const store = createStore();
      const panels = [
        { key: A, name: "Alpha" },
        { key: B, name: "Bravo" },
      ];
      store.dispatch(Panel.reconcileOrder({ panels }));
      const before = store.getState()[Panel.SLICE_NAME];
      store.dispatch(Panel.reconcileOrder({ panels }));
      expect(store.getState()[Panel.SLICE_NAME]).toBe(before);
    });
  });

  describe("reorder", () => {
    const [A, B, C] = Array.from({ length: 3 }, () => uuid.create());
    const seed = Panel.reconcileOrder({
      panels: [
        { key: A, name: "Alpha" },
        { key: B, name: "Bravo" },
        { key: C, name: "Charlie" },
      ],
    });

    // The insertion index counts the moved panel itself, so moving to the last
    // slot arrives as the strip length.
    it("should move a panel toward the end", () => {
      const state = run(seed, Panel.reorder({ key: A, index: 3 }));
      expect(Panel.selectOrder(state)).toEqual([B, C, A]);
    });

    it("should move a panel toward the start", () => {
      const state = run(seed, Panel.reorder({ key: C, index: 0 }));
      expect(Panel.selectOrder(state)).toEqual([C, A, B]);
    });

    // Both slots adjacent to the panel's own pill resolve to its current
    // position, so a drop back in place must not churn the reference.
    it("should leave a drop in place referentially unchanged", () => {
      const store = createStore();
      store.dispatch(seed);
      const before = store.getState()[Panel.SLICE_NAME];
      store.dispatch(Panel.reorder({ key: B, index: 1 }));
      store.dispatch(Panel.reorder({ key: B, index: 2 }));
      expect(store.getState()[Panel.SLICE_NAME]).toBe(before);
    });

    it("should insert a not-yet-reconciled panel at the index", () => {
      const other = uuid.create();
      const state = run(seed, Panel.reorder({ key: other, index: 1 }));
      expect(Panel.selectOrder(state)).toEqual([A, other, B, C]);
    });

    it("should clamp an out-of-range index to the end", () => {
      const state = run(seed, Panel.reorder({ key: A, index: 10 }));
      expect(Panel.selectOrder(state)).toEqual([B, C, A]);
    });
  });
});
