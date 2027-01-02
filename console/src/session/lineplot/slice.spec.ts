// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, deep } from "@synnaxlabs/x";
import { act } from "@testing-library/react";
import { beforeEach, describe, expect, it } from "vitest";

import { LinePlot } from "@/session/lineplot";
import { createSliceStore, documentIn, inWindow } from "@/session/window/testutil";

const storeWith = (slice: LinePlot.SliceState) =>
  createSliceStore({
    name: LinePlot.SLICE_NAME,
    reducer: LinePlot.reducer,
    preloadedState: slice,
    middleware: LinePlot.MIDDLEWARE,
  });

const KEY = "plot-1";
const HELD: LinePlot.ViewportState["view"] = {
  variant: "time",
  timeRange: { start: 100, end: 200 },
  y: { y1: { lower: -5, upper: 5, lines: ["l1"], units: "psi" } },
};
const POSITION: LinePlot.ViewportState["view"] = {
  variant: "position",
  x: { lower: 0.5, upper: 1 },
  y: { lower: 0, upper: 1 },
};
const AUX_WINDOW = "aux-window";

describe("LinePlot Slice", () => {
  let store: ReturnType<typeof storeWith>;

  beforeEach(() => {
    store = storeWith({
      ...LinePlot.ZERO_SLICE_STATE,
      windows: inWindow({ [KEY]: LinePlot.ZERO_STATE }),
    });
  });

  const docOf = (key: string = KEY) =>
    documentIn(store.getState()[LinePlot.SLICE_NAME], key);

  // A window is a viewport: an edit in one window must not reach another window's
  // view of the same document.
  it("should keep each window's view of a document independent", () => {
    store.dispatch(
      LinePlot.setActiveToolbarTab({ key: KEY, tab: "axes", windowKey: AUX_WINDOW }),
    );
    const slice = store.getState()[LinePlot.SLICE_NAME];
    expect(documentIn(slice, KEY, AUX_WINDOW)?.toolbar.activeTab).toBe("axes");
    expect(documentIn(slice, KEY)?.toolbar.activeTab).toBe("data");
  });

  it("should keep the times of a view in the window that shows them", () => {
    store.dispatch(
      LinePlot.storeViewport({ key: KEY, windowKey: AUX_WINDOW, view: HELD }),
    );
    const slice = store.getState()[LinePlot.SLICE_NAME];
    expect(documentIn(slice, KEY, AUX_WINDOW)?.viewport.view).toEqual(HELD);
    expect(documentIn(slice, KEY)?.viewport).toEqual(LinePlot.ZERO_STATE.viewport);
  });

  describe("setActiveToolbarTab", () => {
    it("should set the active toolbar tab", () => {
      act(() => {
        store.dispatch(LinePlot.setActiveToolbarTab({ key: KEY, tab: "axes" }));
      });
      expect(docOf()?.toolbar.activeTab).toBe("axes");
    });

    it("should lazily create the entry when the key does not exist", () => {
      act(
        () =>
          void store.dispatch(
            LinePlot.setActiveToolbarTab({ key: "plot-2", tab: "axes" }),
          ),
      );
      expect(docOf("plot-2")?.toolbar.activeTab).toBe("axes");
    });
  });

  describe("setControlHold", () => {
    it("should set the hold state to true", () => {
      act(() => {
        store.dispatch(LinePlot.setControlHold({ key: KEY, hold: true }));
      });
      expect(docOf()?.control.hold).toBe(true);
    });

    it("should set the hold state to false", () => {
      act(() => {
        store.dispatch(LinePlot.setControlHold({ key: KEY, hold: false }));
      });
      expect(docOf()?.control.hold).toBe(false);
    });

    it("should toggle the hold state when value is undefined", () => {
      expect(docOf()?.control.hold).toBe(false);
      act(() => void store.dispatch(LinePlot.setControlHold({ key: KEY })));
      expect(docOf()?.control.hold).toBe(true);
      act(() => void store.dispatch(LinePlot.setControlHold({ key: KEY })));
      expect(docOf()?.control.hold).toBe(false);
    });
  });

  describe("toggleControlClickMode", () => {
    it("should set the click mode when it is currently null", () => {
      act(() => {
        store.dispatch(LinePlot.toggleControlClickMode({ key: KEY, mode: "measure" }));
      });
      expect(docOf()?.control.clickMode).toBe("measure");
    });

    it("should clear the click mode when it already matches the mode", () => {
      act(() => {
        store.dispatch(LinePlot.toggleControlClickMode({ key: KEY, mode: "measure" }));
        store.dispatch(LinePlot.toggleControlClickMode({ key: KEY, mode: "measure" }));
      });
      expect(docOf()?.control.clickMode).toBeNull();
    });
  });

  describe("setControlEnableTooltip", () => {
    it("should set the tooltip state to true", () => {
      act(() => {
        store.dispatch(LinePlot.setControlEnableTooltip({ key: KEY, enabled: true }));
      });
      expect(docOf()?.control.enableTooltip).toBe(true);
    });

    it("should set the tooltip state to false", () => {
      act(() => {
        store.dispatch(LinePlot.setControlEnableTooltip({ key: KEY, enabled: false }));
      });
      expect(docOf()?.control.enableTooltip).toBe(false);
    });

    it("should toggle the tooltip state when value is undefined", () => {
      const initial = docOf()?.control.enableTooltip;
      act(() => void store.dispatch(LinePlot.setControlEnableTooltip({ key: KEY })));
      expect(docOf()?.control.enableTooltip).toBe(!initial);
      act(() => void store.dispatch(LinePlot.setControlEnableTooltip({ key: KEY })));
      expect(docOf()?.control.enableTooltip).toBe(initial);
    });
  });

  describe("setViewportMode", () => {
    it("should set the viewport mode", () => {
      act(() => {
        store.dispatch(LinePlot.setViewportMode({ key: KEY, mode: "pan" }));
      });
      expect(docOf()?.mode).toBe("pan");
    });
  });

  describe("viewport", () => {
    const viewportOf = () => {
      const viewport = docOf()?.viewport;
      if (viewport == null) throw new Error(`no line plot ${KEY}`);
      return viewport;
    };

    it("should reset the viewport and bump the render trigger on setViewport", () => {
      const before = viewportOf().renderTrigger;
      act(
        () => void store.dispatch(LinePlot.setViewport({ key: KEY, view: POSITION })),
      );
      const viewport = viewportOf();
      expect(viewport.renderTrigger).toBe(before + 1);
      expect(viewport.view).toEqual(POSITION);
    });

    it("should store a held view in place of a position", () => {
      act(() => {
        store.dispatch(LinePlot.storeViewport({ key: KEY, view: POSITION }));
        store.dispatch(LinePlot.storeViewport({ key: KEY, view: HELD }));
      });
      expect(viewportOf()).toEqual({ renderTrigger: 0, view: HELD });
    });

    it("should drop a held view on a reset", () => {
      act(() => {
        store.dispatch(LinePlot.storeViewport({ key: KEY, view: HELD }));
        store.dispatch(LinePlot.setViewport({ key: KEY }));
      });
      expect(viewportOf()).toEqual({
        ...LinePlot.ZERO_STATE.viewport,
        renderTrigger: 1,
      });
    });
  });

  describe("window key", () => {
    it("should not store the window key in the viewport or selection", () => {
      act(() => {
        store.dispatch(LinePlot.setViewport({ key: KEY, view: POSITION }));
        store.dispatch(LinePlot.storeViewport({ key: KEY, view: HELD }));
        store.dispatch(
          LinePlot.setSelection({ key: KEY, box: box.construct(0, 0, 1, 1) }),
        );
      });
      const doc = docOf();
      expect(doc?.viewport).not.toHaveProperty("windowKey");
      expect(doc?.selection).not.toHaveProperty("windowKey");
    });
  });

  describe("selection", () => {
    const A = box.construct({ x: 0.1, y: 0 }, { x: 0.2, y: 1 });
    const B = box.construct({ x: 0.5, y: 0 }, { x: 0.6, y: 1 });
    const TIME_RANGE = { start: 100, end: 200 };
    const select = (b: box.Box) =>
      store.dispatch(LinePlot.setSelection({ key: KEY, box: b }));
    const storeTimeRange = (b: box.Box) =>
      store.dispatch(
        LinePlot.storeSelectionTimeRange({ key: KEY, box: b, timeRange: TIME_RANGE }),
      );

    it("should store the time range of the selected box", () => {
      act(() => {
        select(A);
        storeTimeRange(A);
      });
      expect(docOf()?.selection).toEqual({ box: A, timeRange: TIME_RANGE });
    });

    it("should clear the time range of the last box on a new selection", () => {
      act(() => {
        select(A);
        storeTimeRange(A);
        select(B);
      });
      expect(docOf()?.selection).toEqual({ box: B, timeRange: null });
    });

    it("should drop a time range that arrives after a new selection", () => {
      act(() => {
        select(A);
        select(B);
        storeTimeRange(A);
      });
      expect(docOf()?.selection.timeRange).toBeNull();
    });

    it("should drop a time range that arrives after a view change", () => {
      act(() => {
        select(A);
        store.dispatch(LinePlot.storeViewport({ key: KEY, view: HELD }));
        storeTimeRange(A);
      });
      expect(docOf()?.selection.timeRange).toBeNull();
    });
  });

  describe("storeBreaks", () => {
    const SELECTION = box.construct({ x: 0.1, y: 0.2 }, { x: 0.3, y: 0.4 });
    const storeBreaks = () =>
      store.dispatch(
        LinePlot.storeBreaks({
          key: KEY,
          open: [5],
          view: HELD,
          selection: SELECTION,
        }),
      );

    it("should store the open breaks with the view and the selection", () => {
      act(() => {
        storeBreaks();
      });
      const doc = docOf();
      expect(doc?.breaks.open).toEqual([5]);
      expect(doc?.viewport).toEqual({ renderTrigger: 0, view: HELD });
      expect(doc?.selection.box).toEqual(SELECTION);
    });

    it("should keep the time range of the selection", () => {
      const timeRange = { start: 100, end: 200 };
      act(() => {
        store.dispatch(LinePlot.setSelection({ key: KEY, box: SELECTION }));
        store.dispatch(
          LinePlot.storeSelectionTimeRange({ key: KEY, box: SELECTION, timeRange }),
        );
        storeBreaks();
      });
      expect(docOf()?.selection.timeRange).toEqual(timeRange);
    });

    it("should close every break on setViewport", () => {
      act(() => {
        storeBreaks();
        store.dispatch(LinePlot.setViewport({ key: KEY }));
      });
      expect(docOf()?.breaks.open).toEqual([]);
    });
  });

  describe("setSelectedRule", () => {
    it("should set the selected rules and switch to the rules tab", () => {
      act(() => {
        store.dispatch(LinePlot.setSelectedRule({ key: KEY, ruleKey: ["r1", "r2"] }));
      });
      expect(docOf()?.selectedRules).toEqual(["r1", "r2"]);
      expect(docOf()?.toolbar.activeTab).toBe("rules");
    });

    it("should accept a single rule key", () => {
      act(() => {
        store.dispatch(LinePlot.setSelectedRule({ key: KEY, ruleKey: "r1" }));
      });
      expect(docOf()?.selectedRules).toEqual(["r1"]);
    });
  });

  describe("setMeasureMode", () => {
    it("should set the measure mode", () => {
      act(() => {
        store.dispatch(LinePlot.setMeasureMode({ key: KEY, mode: "two" }));
      });
      expect(docOf()?.measure.mode).toBe("two");
    });
  });

  describe("setBreaksHidden", () => {
    it("should hide and re-show breaks", () => {
      act(
        () => void store.dispatch(LinePlot.setBreaksHidden({ key: KEY, hidden: true })),
      );
      expect(docOf()?.breaks.hidden).toBe(true);
      act(
        () =>
          void store.dispatch(LinePlot.setBreaksHidden({ key: KEY, hidden: false })),
      );
      expect(docOf()?.breaks.hidden).toBe(false);
    });

    it("should reset the zoom and close the open breaks", () => {
      act(() => {
        store.dispatch(
          LinePlot.storeBreaks({
            key: KEY,
            open: [5],
            view: HELD,
            selection: box.construct({ x: 0.1, y: 0.2 }, { x: 0.3, y: 0.4 }),
          }),
        );
      });
      const before = docOf()?.viewport.renderTrigger ?? 0;
      act(
        () => void store.dispatch(LinePlot.setBreaksHidden({ key: KEY, hidden: true })),
      );
      const doc = docOf();
      expect(doc?.viewport.renderTrigger).toBe(before + 1);
      expect(doc?.viewport.view).toEqual(LinePlot.ZERO_STATE.viewport.view);
      expect(doc?.breaks.open).toEqual([]);
      expect(box.areaIsZero(doc?.selection.box ?? box.ZERO)).toBe(true);
    });
  });

  describe("setRangeAnnotationsVisible", () => {
    it("should hide and re-show range annotations", () => {
      act(
        () =>
          void store.dispatch(
            LinePlot.setRangeAnnotationsVisible({ key: KEY, visible: false }),
          ),
      );
      expect(docOf()?.annotations.visible).toBe(false);
      act(
        () =>
          void store.dispatch(
            LinePlot.setRangeAnnotationsVisible({ key: KEY, visible: true }),
          ),
      );
      expect(docOf()?.annotations.visible).toBe(true);
    });
  });

  describe("remove", () => {
    it("should remove a plot by key", () => {
      act(() => {
        store.dispatch(LinePlot.setActiveToolbarTab({ key: KEY, tab: "lines" }));
      });
      expect(docOf()?.toolbar.activeTab).toBe("lines");
      act(() => void store.dispatch(LinePlot.remove({ keys: [KEY] })));
      expect(docOf()).toBeUndefined();
    });

    it("should ignore keys that do not exist", () => {
      act(() => {
        store.dispatch(LinePlot.remove({ keys: ["absent"] }));
      });
      expect(docOf()).toEqual(LinePlot.ZERO_STATE);
    });
  });

  describe("setOfTasks", () => {
    it("should keep the line plot of each set of tasks", () => {
      store.dispatch(LinePlot.setOfTasks({ tasks: "a,b", key: KEY }));
      store.dispatch(LinePlot.setOfTasks({ tasks: "a", key: "plot-2" }));
      expect(store.getState()[LinePlot.SLICE_NAME].tasks).toEqual({
        "a,b": KEY,
        a: "plot-2",
      });
    });
  });

  it("should apply defaults to every nested object", () => {
    const zero = LinePlot.ZERO_STATE;
    expect(zero.control.hold).toBe(false);
    expect(zero.control.enableTooltip).toBe(true);
    expect(zero.toolbar.activeTab).toBe("data");
    expect(zero.measure.mode).toBe("one");
    expect(zero.annotations.visible).toBe(true);
    expect(zero.breaks.open).toEqual([]);
    expect(zero.breaks.hidden).toBe(false);
    expect(zero.selectedRules).toEqual([]);
    expect(zero.hiddenLines).toEqual([]);
  });
});

describe("persistence", () => {
  const purge = (doc: Partial<LinePlot.State>): LinePlot.State | undefined => {
    const slice: LinePlot.SliceState = {
      version: 0,
      windows: inWindow({ [KEY]: { ...LinePlot.ZERO_STATE, ...doc } }),
      tasks: {},
    };
    let state = deep.copy(storeWith(slice).getState());
    LinePlot.PERSIST_EXCLUDE.forEach((exclude) => (state = exclude(state)));
    return documentIn(state[LinePlot.SLICE_NAME], KEY);
  };

  // A selection is the state of an edit in progress, so it does not outlive the
  // session that made it.
  it("should clear the selection on the way to disk", () => {
    expect(purge({ selectedRules: ["r1", "r2"] })?.selectedRules).toEqual([]);
  });

  it("should clear the selection box and its time range on the way to disk", () => {
    const selection = {
      box: box.construct(0, 0, 1, 1),
      timeRange: { start: 100, end: 200 },
    };
    expect(purge({ selection })?.selection).toEqual(LinePlot.ZERO_STATE.selection);
  });

  it("should keep the times of a held view that has a selection on the way to disk", () => {
    const viewport = { renderTrigger: 0, view: HELD };
    const selection = {
      box: box.construct(0, 0, 1, 1),
      timeRange: { start: 120, end: 180 },
    };
    const doc = purge({ viewport, selection });
    expect(doc?.viewport).toEqual(viewport);
    expect(doc?.selection).toEqual(LinePlot.ZERO_STATE.selection);
  });

  it("should parse a stored slice that has no plots of tasks", () => {
    expect(LinePlot.sliceStateZ.parse({ version: 0, windows: {} }).tasks).toEqual({});
  });

  it("should open the rules tab of a plot stored under its old name", () => {
    const stored = {
      version: 0,
      windows: inWindow({
        [KEY]: { toolbar: { activeTab: "annotations" }, hiddenLines: ["l1"] },
      }),
    };
    const doc = documentIn(LinePlot.sliceStateZ.parse(stored), KEY);
    expect(doc?.toolbar.activeTab).toBe("rules");
    expect(doc?.hiddenLines).toEqual(["l1"]);
  });

  it("should leave the rest of the document alone", () => {
    // Hidden lines are how the window looks at the plot, so they survive.
    expect(purge({ selectedRules: ["r1"], hiddenLines: ["l1"] })?.hiddenLines).toEqual([
      "l1",
    ]);
  });

  describe("stored state", () => {
    const parse = (doc: Record<string, unknown>) => {
      const slice = { version: 0, windows: { main: { [KEY]: doc } } };
      return LinePlot.sliceStateZ.parse(slice).windows.main[KEY];
    };

    it("should parse a document that Console 0.62.2 stored", () => {
      const STORED_BOX = {
        one: { x: 0.1, y: 0 },
        two: { x: 0.3, y: 1 },
        root: { x: "left", y: "top" },
      };
      const doc = parse({
        viewport: {
          renderTrigger: 3,
          zoom: { width: 0.5, height: 0.25 },
          pan: { x: 0.25, y: 0.5 },
        },
        selection: { box: STORED_BOX },
        mode: "pan",
        control: { hold: true, clickMode: null, enableTooltip: false },
        toolbar: { activeTab: "axes" },
        measure: { mode: "two" },
        annotations: { visible: false },
        selectedRules: ["r1"],
        hiddenLines: ["l1"],
      });
      expect(doc.viewport).toEqual({
        renderTrigger: 0,
        view: {
          variant: "position",
          x: { lower: 0.25, upper: 0.75 },
          y: { lower: 0.5, upper: 0.75 },
        },
      });
      expect(doc.selection).toEqual({ box: STORED_BOX, timeRange: null });
      expect(doc.mode).toBe("pan");
      expect(doc.control.hold).toBe(true);
      expect(doc.hiddenLines).toEqual(["l1"]);
    });

    it.each([HELD, POSITION])("should parse the view it stores", (view) => {
      const doc = { ...LinePlot.ZERO_STATE, viewport: { renderTrigger: 2, view } };
      expect(parse(doc)).toEqual(doc);
    });

    it("should parse a document with no viewport", () => {
      expect(parse({ mode: "pan" }).viewport).toEqual(LinePlot.ZERO_STATE.viewport);
    });
  });
});
