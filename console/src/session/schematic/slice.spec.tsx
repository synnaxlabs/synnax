// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { MAIN_WINDOW } from "@synnaxlabs/drift";
import { color } from "@synnaxlabs/x";
import { renderHook } from "@testing-library/react";
import type { FC, PropsWithChildren, ReactElement } from "react";
import { Provider } from "react-redux";
import { beforeEach, describe, expect, it } from "vitest";

import { Schematic } from "@/session/schematic";
import { Window } from "@/session/window";
import {
  createSliceStore,
  documentIn,
  DRIFT_STATE,
  inWindow,
} from "@/session/window/testutil";

const storeWith = (slice: Schematic.SliceState) =>
  createSliceStore({
    name: Schematic.SLICE_NAME,
    reducer: Schematic.reducer,
    preloadedState: slice,
    middleware: Schematic.MIDDLEWARE,
  });

const KEY = "schematic-1";
const AUX_WINDOW = "aux-window";

describe("Schematic Slice", () => {
  let store: ReturnType<typeof storeWith>;

  beforeEach(() => {
    store = storeWith(Schematic.ZERO_SLICE_STATE);
  });

  const wrapper: FC<PropsWithChildren> = ({ children }): ReactElement => (
    <Provider store={store}>{children}</Provider>
  );

  const read = <R,>(
    useGetter: () => (args?: { key?: schematic.Key }) => R,
    key: string = KEY,
  ): R => {
    const { result } = renderHook(useGetter, { wrapper });
    return result.current({ key });
  };

  const schematics = () =>
    store.getState()[Schematic.SLICE_NAME].windows[MAIN_WINDOW] ?? {};

  // A window is a viewport: an edit in one window must not reach another window's
  // view of the same document.
  it("should keep each window's view of a document independent", () => {
    store.dispatch(Schematic.create({ key: KEY }));
    store.dispatch(Schematic.create({ key: KEY, windowKey: AUX_WINDOW }));
    store.dispatch(
      Schematic.setEditable({ key: KEY, editable: false, windowKey: AUX_WINDOW }),
    );
    const slice = store.getState()[Schematic.SLICE_NAME];
    expect(documentIn(slice, KEY, AUX_WINDOW)?.editable).toBe(false);
    expect(documentIn(slice, KEY)?.editable).toBe(true);
  });

  describe("create", () => {
    it("should bootstrap session state from ZERO_STATE for the key", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      expect(read(Schematic.useGet)).toEqual(Schematic.ZERO_STATE);
    });

    it("should create multiple schematics independently", () => {
      store.dispatch(Schematic.create({ key: "schematic-1" }));
      store.dispatch(Schematic.create({ key: "schematic-2" }));
      expect(Object.keys(schematics())).toHaveLength(2);
    });

    it("should apply provided fields over the defaults", () => {
      store.dispatch(Schematic.create({ key: KEY, editable: true }));
      expect(read(Schematic.useGet).editable).toBe(true);
    });

    it("should not overwrite an existing entry", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setEditable({ key: KEY, editable: true }));
      store.dispatch(Schematic.create({ key: KEY }));
      expect(read(Schematic.useGet).editable).toBe(true);
    });
  });

  describe("setSelected", () => {
    it("should set the selected elements", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a", "b"] }));
      expect(read(Schematic.useGet).selected).toEqual(["a", "b"]);
    });

    it("should switch the toolbar to properties when something is selected", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      expect(read(Schematic.useGet).toolbar.selectedTab).toBe("properties");
    });

    it("should switch the toolbar back to symbols when nothing is selected", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: [] }));
      expect(read(Schematic.useGet).toolbar.selectedTab).toBe("symbols");
    });

    it("should keep the toolbar tab when the selection is a placed symbol", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(
        Schematic.setSelected({ key: KEY, selected: ["a"], placed: true }),
      );
      expect(read(Schematic.useGet).selected).toEqual(["a"]);
      expect(read(Schematic.useGet).toolbar.selectedTab).toBe("symbols");
    });

    it("should lazily create the entry when the key does not exist", () => {
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      expect(read(Schematic.useGet).selected).toEqual(["a"]);
    });
  });

  describe("setControlStatus", () => {
    it("should set the control status", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setControlStatus({ key: KEY, status: "acquired" }));
      expect(read(Schematic.useGet).control.status).toBe("acquired");
    });

    it("should clear the selection and disable editing when control is acquired", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setEditable({ key: KEY, editable: true }));
      store.dispatch(Schematic.setControlStatus({ key: KEY, status: "acquired" }));
      expect(read(Schematic.useGet).selected).toEqual([]);
      expect(read(Schematic.useGet).editable).toBe(false);
    });

    it("should leave the properties tab when control clears the selection", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setControlStatus({ key: KEY, status: "acquired" }));
      expect(read(Schematic.useGet).toolbar.selectedTab).toBe("symbols");
    });

    it("should keep a tab that does not depend on the selection", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.selectToolbarTab({ key: KEY, tab: "control" }));
      store.dispatch(Schematic.setControlStatus({ key: KEY, status: "acquired" }));
      expect(read(Schematic.useGet).toolbar.selectedTab).toBe("control");
    });

    it("should not touch selection or editing for non-acquired statuses", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setEditable({ key: KEY, editable: true }));
      store.dispatch(Schematic.setControlStatus({ key: KEY, status: "released" }));
      expect(read(Schematic.useGet).selected).toEqual(["a"]);
      expect(read(Schematic.useGet).editable).toBe(true);
    });
  });

  describe("setControlAuthority", () => {
    it("should set the control authority", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setControlAuthority({ key: KEY, authority: 200 }));
      expect(read(Schematic.useGet).control.authority).toBe(200);
    });
  });

  describe("legend", () => {
    it("should move the legend", () => {
      const position = {
        x: 5,
        y: 6,
        root: { x: "left", y: "top" },
        units: { x: "px", y: "px" },
      } as const;
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.moveLegend({ key: KEY, position }));
      expect(read(Schematic.useGet).legend.position).toEqual(position);
    });

    it("should set the legend colors", () => {
      const colors = { a: color.TRANSPARENT };
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setLegendColors({ key: KEY, colors }));
      expect(read(Schematic.useGet).legend.colors).toEqual(colors);
    });

    it("should set the legend visibility", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setLegendVisible({ key: KEY, visible: false }));
      expect(read(Schematic.useGet).legend.visible).toBe(false);
    });
  });

  describe("toolbar", () => {
    it("should set the active toolbar tab", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.selectToolbarTab({ key: KEY, tab: "properties" }));
      expect(read(Schematic.useGet).toolbar.selectedTab).toBe("properties");
    });

    it("should set the selected symbol group", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelectedSymbolGroup({ key: KEY, group: "valves" }));
      expect(read(Schematic.useGet).toolbar.selectedSymbolGroup).toBe("valves");
    });

    it("should offer the full set of symbols by default", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      expect(read(Schematic.useGet).toolbar.symbolSet).toBe("full");
    });

    it.each([
      ["keep the general group", "general", "general"],
      ["select the twin of a group of built-ins", "valves", "iso_valves"],
      ["select the general group for a group with no twin", "sensors", "general"],
      [
        "keep a group of custom symbols",
        "5c8f3b5e-1b2a-4c3d-9e4f-0a1b2c3d4e5f",
        "5c8f3b5e-1b2a-4c3d-9e4f-0a1b2c3d4e5f",
      ],
    ])("should %s on a pick of the ISO set", (_, group, selected) => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelectedSymbolGroup({ key: KEY, group }));
      store.dispatch(Schematic.setSymbolSet({ key: KEY, set: "iso" }));
      expect(read(Schematic.useGet).toolbar).toMatchObject({
        symbolSet: "iso",
        selectedSymbolGroup: selected,
      });
    });

    it("should select the twin of an ISO group on a pick of the full set", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSymbolSet({ key: KEY, set: "iso" }));
      store.dispatch(
        Schematic.setSelectedSymbolGroup({ key: KEY, group: "iso_meters" }),
      );
      store.dispatch(Schematic.setSymbolSet({ key: KEY, set: "full" }));
      expect(read(Schematic.useGet).toolbar).toMatchObject({
        symbolSet: "full",
        selectedSymbolGroup: "meters",
      });
    });

    it("should leave the properties tab unset by default", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      expect(read(Schematic.useGet).toolbar.propertiesTab).toBeUndefined();
    });

    it("should set the properties tab", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setPropertiesTab({ key: KEY, tab: "style" }));
      expect(read(Schematic.useGet).toolbar.propertiesTab).toBe("style");
    });

    it("should open the symbols tab to change the selected symbols", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setChanging({ key: KEY, changing: true }));
      expect(read(Schematic.useGet).toolbar).toMatchObject({
        selectedTab: "symbols",
        changing: true,
      });
    });

    it("should return to the properties tab when a change ends", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setChanging({ key: KEY, changing: true }));
      store.dispatch(Schematic.setChanging({ key: KEY, changing: false }));
      expect(read(Schematic.useGet).toolbar).toMatchObject({
        selectedTab: "properties",
        changing: false,
      });
    });

    it("should end a change when the tab changes", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setChanging({ key: KEY, changing: true }));
      store.dispatch(Schematic.selectToolbarTab({ key: KEY, tab: "symbols" }));
      expect(read(Schematic.useGet).toolbar.changing).toBe(false);
    });

    it("should end a change when the selection changes", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setChanging({ key: KEY, changing: true }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["b"] }));
      expect(read(Schematic.useGet).toolbar.changing).toBe(false);
    });

    it("should end a change when editing is disabled", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setChanging({ key: KEY, changing: true }));
      store.dispatch(Schematic.setEditable({ key: KEY, editable: false }));
      expect(read(Schematic.useGet).toolbar.changing).toBe(false);
    });

    it("should keep the properties tab when the selection changes", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setPropertiesTab({ key: KEY, tab: "style" }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["b"] }));
      expect(read(Schematic.useGet).toolbar.propertiesTab).toBe("style");
    });
  });

  describe("setEditable", () => {
    it("should enable editing", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setEditable({ key: KEY, editable: true }));
      expect(read(Schematic.useGet).editable).toBe(true);
    });

    it("should clear the selection when editing is disabled", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setEditable({ key: KEY, editable: false }));
      expect(read(Schematic.useGet).selected).toEqual([]);
    });

    it("should leave the properties tab when disabling editing clears the selection", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setSelected({ key: KEY, selected: ["a"] }));
      store.dispatch(Schematic.setEditable({ key: KEY, editable: false }));
      expect(read(Schematic.useGet).toolbar.selectedTab).toBe("symbols");
    });
  });

  describe("setFitViewOnResize", () => {
    it("should set fit view on resize", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setFitViewOnResize({ key: KEY, fitViewOnResize: true }));
      expect(read(Schematic.useGet).fitViewOnResize).toBe(true);
    });
  });

  describe("setTooltipsDisabled", () => {
    it("should disable and re-enable tooltips for only the keyed schematic", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.create({ key: "other" }));
      store.dispatch(
        Schematic.setTooltipsDisabled({ key: KEY, tooltipsDisabled: true }),
      );
      expect(read(Schematic.useGet).tooltipsDisabled).toBe(true);
      expect(read(Schematic.useGet, "other").tooltipsDisabled).toBe(false);
      store.dispatch(
        Schematic.setTooltipsDisabled({ key: KEY, tooltipsDisabled: false }),
      );
      expect(read(Schematic.useGet).tooltipsDisabled).toBe(false);
    });
  });

  describe("setLens", () => {
    it("should keep a lens for only the keyed schematic", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.create({ key: "other" }));
      store.dispatch(Schematic.setLens({ key: KEY, lens: "controls" }));
      expect(read(Schematic.useGet).lens).toBe("controls");
      expect(read(Schematic.useGet, "other").lens).toBe("all");
    });
  });

  describe("setSnap", () => {
    it("should set the snap state of only the keyed schematic", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.create({ key: "other" }));
      const snap = { disabled: true, mode: "box" } as const;
      store.dispatch(Schematic.setSnap({ key: KEY, snap }));
      expect(read(Schematic.useGet).snap).toEqual(snap);
      expect(read(Schematic.useGet, "other").snap).toEqual(Schematic.ZERO_STATE.snap);
    });
  });

  describe("setLayers", () => {
    it("should set the layers panel of only the keyed schematic", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.create({ key: "other" }));
      const layers = { hidden: true, width: 320 };
      store.dispatch(Schematic.setLayers({ key: KEY, layers }));
      expect(read(Schematic.useGet).layers).toEqual(layers);
      expect(read(Schematic.useGet, "other").layers).toEqual(
        Schematic.ZERO_STATE.layers,
      );
    });
  });

  describe("viewport", () => {
    it("should merge the viewport over the existing one", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(
        Schematic.setViewport({
          key: KEY,
          viewport: { position: { x: 10, y: 20 }, zoom: 3 },
        }),
      );
      const viewport = read(Schematic.useGetViewport);
      expect(viewport.position).toEqual({ x: 10, y: 20 });
      expect(viewport.zoom).toBe(3);
      expect(viewport.mode).toBe(Schematic.ZERO_STATE.viewport.mode);
    });

    it("should set the viewport mode without touching position or zoom", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.setViewportMode({ key: KEY, mode: "pan" }));
      const viewport = read(Schematic.useGetViewport);
      expect(viewport.mode).toBe("pan");
      expect(viewport.position).toEqual(Schematic.ZERO_STATE.viewport.position);
    });
  });

  describe("remove", () => {
    it("should remove a schematic by key", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.remove({ keys: [KEY] }));
      expect(schematics()[KEY]).toBeUndefined();
    });

    it("should remove multiple schematics at once", () => {
      store.dispatch(Schematic.create({ key: "schematic-1" }));
      store.dispatch(Schematic.create({ key: "schematic-2" }));
      store.dispatch(Schematic.remove({ keys: ["schematic-1", "schematic-2"] }));
      expect(Object.keys(schematics())).toHaveLength(0);
    });

    it("should ignore keys that do not exist", () => {
      store.dispatch(Schematic.create({ key: KEY }));
      store.dispatch(Schematic.remove({ keys: ["absent"] }));
      expect(read(Schematic.useGet)).toEqual(Schematic.ZERO_STATE);
    });
  });

  describe("copyProperties", () => {
    const createValve = (): schematic.ElementConfig =>
      schematic.elementConfigZ.parse({
        variant: "symbol",
        spec: { type: "builtin", name: "valve" },
      });

    it("should start with nothing copied", () => {
      const { result } = renderHook(Schematic.useSelectCopied, { wrapper });
      expect(result.current).toBeNull();
    });

    it("should keep the copied config for every window and document", () => {
      const config = createValve();
      store.dispatch(Schematic.copyProperties({ config }));
      const { result } = renderHook(Schematic.useSelectCopied, { wrapper });
      expect(result.current).toEqual(config);
      expect(store.getState()[Schematic.SLICE_NAME].windows).toEqual({});
    });

    it("should replace the config copied before", () => {
      store.dispatch(Schematic.copyProperties({ config: createValve() }));
      const pipe = schematic.elementConfigZ.parse({ variant: "pipe" });
      store.dispatch(Schematic.copyProperties({ config: pipe }));
      expect(store.getState()[Schematic.SLICE_NAME].copied?.variant).toBe("pipe");
    });
  });

  describe("recordSymbolUse", () => {
    const record = (...symbols: string[]) =>
      symbols.forEach((symbol) =>
        store.dispatch(Schematic.recordSymbolUse({ symbol })),
      );

    it("should list the symbols placed last, newest first, for every window", () => {
      record("tank", "ball_valve");
      const { result } = renderHook(Schematic.useSelectRecentSymbols, { wrapper });
      expect(result.current).toEqual(["ball_valve", "tank"]);
      expect(store.getState()[Schematic.SLICE_NAME].windows).toEqual({});
    });

    it("should move a symbol placed again to the front", () => {
      record("tank", "ball_valve", "tank");
      expect(store.getState()[Schematic.SLICE_NAME].recentSymbols).toEqual([
        "tank",
        "ball_valve",
      ]);
    });

    it("should keep the 20 symbols placed last", () => {
      record(...Array.from({ length: 25 }, (_, i) => `s${i}`));
      const recent = store.getState()[Schematic.SLICE_NAME].recentSymbols;
      expect(recent).toHaveLength(20);
      expect(recent[0]).toBe("s24");
      expect(recent.at(-1)).toBe("s5");
    });
  });

  describe("zero state", () => {
    it("should hold the defaults for a new schematic", () => {
      const zero = Schematic.ZERO_STATE;
      expect(zero.control.authority).toBe(1);
      expect(zero.control.status).toBe("released");
      expect(zero.legend.visible).toBe(true);
      expect(zero.toolbar.selectedTab).toBe("symbols");
      expect(zero.viewport.zoom).toBe(1);
      expect(zero.editable).toBe(true);
      expect(zero.fitViewOnResize).toBe(false);
      expect(zero.tooltipsDisabled).toBe(false);
      expect(zero.lens).toBe("all");
      expect(zero.snap).toEqual({ disabled: false, mode: "partner" });
      expect(zero.layers).toEqual({ hidden: false, width: 240 });
      expect(zero.selected).toEqual([]);
    });
  });
});

describe("persistence", () => {
  const createAcquired = (): Schematic.State => ({
    ...structuredClone(Schematic.ZERO_STATE),
    control: { ...Schematic.ZERO_STATE.control, status: "acquired" },
  });

  const persist = (documents: Record<string, Schematic.State>) => {
    const stored = {
      ...DRIFT_STATE,
      [Schematic.SLICE_NAME]: {
        version: 1 as const,
        windows: inWindow(structuredClone(documents)),
        copied: schematic.elementConfigZ.parse({ variant: "pipe" }),
        recentSymbols: ["tank", "ball_valve"],
      },
    };
    Schematic.PERSIST_EXCLUDE.forEach((exclude) => exclude(stored));
    const purged = (key: string = KEY) => documentIn(stored[Schematic.SLICE_NAME], key);
    const { copied, recentSymbols } = stored[Schematic.SLICE_NAME];
    return Object.assign(purged, { copied, recentSymbols });
  };

  it("should release control on every schematic", () => {
    const purged = persist({
      "schematic-1": createAcquired(),
      "schematic-2": createAcquired(),
    });
    expect(purged("schematic-1")?.control.status).toBe("released");
    expect(purged("schematic-2")?.control.status).toBe("released");
  });

  // A selection is the state of an edit in progress, so it does not outlive the
  // session that made it.
  it("should clear the selection", () => {
    const purged = persist({
      [KEY]: { ...Schematic.ZERO_STATE, selected: ["a", "b"] },
    });
    expect(purged()?.selected).toEqual([]);
  });

  it("should leave the properties tab with the selection", () => {
    const purged = persist({
      [KEY]: {
        ...Schematic.ZERO_STATE,
        selected: ["a"],
        toolbar: { ...Schematic.ZERO_STATE.toolbar, selectedTab: "properties" },
      },
    });
    expect(purged()?.toolbar.selectedTab).toBe("symbols");
  });

  it("should leave other fields untouched", () => {
    const purged = persist({ [KEY]: { ...createAcquired(), tooltipsDisabled: true } });
    expect(purged()?.tooltipsDisabled).toBe(true);
  });

  // Copied properties wait for a paste in the session that copied them.
  it("should clear the copied properties", () => {
    expect(persist({}).copied).toBeNull();
  });

  it("should keep the recent symbols", () => {
    expect(persist({}).recentSymbols).toEqual(["tank", "ball_valve"]);
  });
});

describe("sliceStateZ", () => {
  it("should lift version 0 legend colors to a byte alpha", () => {
    const parsed = Schematic.sliceStateZ.parse({
      version: 0,
      windows: {
        main: {
          s1: {
            legend: {
              colors: {
                a: [255, 0, 0, 1],
                b: [0, 255, 0, 0.5],
                c: [0, 0, 255, 0.003],
                d: [1, 2, 3, 0],
                e: [4, 5, 6, 1.5],
              },
            },
          },
        },
      },
    });
    expect(parsed.version).toBe(1);
    expect(parsed.windows.main.s1.legend.colors).toEqual({
      a: [255, 0, 0, 255],
      b: [0, 255, 0, 128],
      c: [0, 0, 255, 1],
      d: [1, 2, 3, 0],
      e: [4, 5, 6, 255],
    });
  });

  // A v0.61 Console stored a window partition as its windows entry alone, with no
  // version key.
  it("should lift the legend colors of a slice stored with no version", () => {
    const stored = {
      control: { authority: 1, status: "released" },
      selected: [],
      legend: {
        visible: false,
        position: {
          x: 24,
          y: 24,
          root: { x: "left", y: "top" },
          units: { x: "px", y: "px" },
        },
        colors: { a: [255, 0, 0, 1], b: [0, 255, 0, 0.5], c: [1, 2, 3, 0] },
      },
      toolbar: {
        selectedTab: "symbols",
        selectedSymbolGroup: "general",
        changing: false,
      },
      editable: false,
      fitViewOnResize: true,
      tooltipsDisabled: true,
      viewport: { position: { x: 5, y: 10 }, zoom: 2, mode: "select" },
    };
    const parsed = Schematic.sliceStateZ.parse({ windows: { main: { s1: stored } } });
    expect(parsed.version).toBe(1);
    expect(parsed.windows.main.s1).toEqual({
      ...stored,
      lens: "all",
      legend: {
        ...stored.legend,
        colors: { a: [255, 0, 0, 255], b: [0, 255, 0, 128], c: [1, 2, 3, 0] },
      },
      toolbar: { ...stored.toolbar, symbolSet: "full" },
      snap: { disabled: false, mode: "partner" },
      layers: { hidden: false, width: 240 },
    });
  });

  it("should keep version 1 legend colors as they are", () => {
    const parsed = Schematic.sliceStateZ.parse({
      version: 1,
      windows: { main: { s1: { legend: { colors: { a: [255, 0, 0, 1] } } } } },
    });
    expect(parsed.windows.main.s1.legend.colors).toEqual({ a: [255, 0, 0, 1] });
  });

  // A Console reads a newer session through its own schema, so a properties tab that
  // only the newer Console has fails the parse, and the session drops the slice.
  it.each([
    { tab: "arrange", verdict: "accept", success: true },
    { tab: "future", verdict: "refuse", success: false },
  ])("should $verdict a stored $tab properties tab", ({ tab, success }) => {
    const stored = {
      version: 1,
      windows: { main: { s1: { toolbar: { propertiesTab: tab } } } },
    };
    expect(Schematic.sliceStateZ.safeParse(stored).success).toBe(success);
  });

  it("should parse an empty slice as version 1", () => {
    expect(Schematic.sliceStateZ.parse({})).toEqual({
      version: 1,
      windows: {},
      copied: null,
      recentSymbols: [],
    });
  });
});

describe("window partition round trip", () => {
  it("should keep legend colors through a save and load", () => {
    const state = Schematic.sliceStateZ.parse({
      version: 1,
      windows: { main: { s1: { legend: { colors: { a: [255, 0, 0, 255] } } } } },
    });
    const stored = JSON.parse(JSON.stringify(Window.LENS.narrow(state, "main")));
    const loaded = Schematic.sliceStateZ.parse(stored);
    expect(loaded.windows.main.s1.legend.colors).toEqual({ a: [255, 0, 0, 255] });
  });
});
