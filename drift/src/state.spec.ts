// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  createNextState,
  current,
  isDraft,
  type PayloadAction,
} from "@reduxjs/toolkit";
import { deep } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import {
  createWindow,
  focusWindow,
  MAIN_WINDOW,
  reducer,
  restoreWindows,
  setWindowMaxSize,
  setWindowMinSize,
  setWindowPosition,
  setWindowSize,
  setWindowTitle,
  type SliceState,
  type StoreState,
  type WindowState,
  ZERO_SLICE_STATE,
} from "@/index";
import {
  configureMockStore,
  createWindowState,
  MockRuntime,
  mustWindow,
} from "@/testutil";

const reserved = (key: string, props: Partial<WindowState> = {}): WindowState =>
  createWindowState({ key, reserved: true, ...props });

const prerender = (): WindowState =>
  createWindowState({ key: "prerender", visible: false });

// The action a runtime dispatches when the window it drives changes.
const runtimeProps = (payload: Partial<WindowState> & { label: string }) => ({
  type: "drift/runtimeSetWindowProps",
  payload,
});

const sliceState = (windows: Record<string, WindowState>): SliceState => {
  const labelKeys: Record<string, string> = {};
  const keyLabels: Record<string, string> = {};
  Object.entries(windows).forEach(([label, win]) => {
    if (!win.reserved) return;
    labelKeys[label] = win.key;
    keyLabels[win.key] = label;
  });
  return { ...ZERO_SLICE_STATE, windows, labelKeys, keyLabels };
};

describe("createWindow", () => {
  const noPrerender: SliceState = {
    ...ZERO_SLICE_STATE,
    config: { ...ZERO_SLICE_STATE.config, enablePrerender: false },
  };

  // The main window sits at 100,100 and is 1000x800, so its center is 600,500. A
  // 400x200 window centered on it starts at 400,400.
  const withMain = (config: Partial<SliceState["config"]> = {}): SliceState => ({
    ...sliceState({
      [MAIN_WINDOW]: reserved(MAIN_WINDOW, {
        ordinal: 1,
        position: { x: 100, y: 100 },
        size: { width: 1000, height: 800 },
      }),
    }),
    config: { ...ZERO_SLICE_STATE.config, enablePrerender: false, ...config },
  });

  const created = (s: SliceState, size?: { width: number; height: number }) =>
    mustWindow(
      reducer(s, createWindow({ key: "a", label: "la", prerenderLabel: "pa", size })),
      "la",
    );

  it("should center a new window on the main window", () => {
    expect(created(withMain(), { width: 400, height: 200 }).position).toEqual({
      x: 400,
      y: 400,
    });
  });

  it("should center a sizeless window using the default window props", () => {
    const s = withMain({ defaultWindowProps: { size: { width: 400, height: 200 } } });
    expect(created(s).position).toEqual({ x: 400, y: 400 });
  });

  // Centering a window of unknown size would place its top left at the main window's
  // center, dropping it well below and right of where it belongs.
  it("should leave a sizeless window unplaced when no default size exists", () => {
    expect(created(withMain()).position).toBeUndefined();
  });

  it("should leave a window unplaced when the slice has no main window", () => {
    const s: SliceState = { ...noPrerender, windows: {}, labelKeys: {}, keyLabels: {} };
    const win = created(s, { width: 400, height: 200 });
    expect(win.key).toEqual("a");
    expect(win.position).toBeUndefined();
  });

  it("should keep a position the caller asked for", () => {
    const s = withMain({ defaultWindowProps: { size: { width: 400, height: 200 } } });
    const next = reducer(
      s,
      createWindow({
        key: "a",
        label: "la",
        prerenderLabel: "pa",
        position: { x: 12, y: 34 },
      }),
    );
    expect(next.windows.la?.position).toEqual({ x: 12, y: 34 });
  });

  it("should assign increasing ordinals to freshly created windows", () => {
    let s = noPrerender;
    s = reducer(s, createWindow({ key: "a", label: "la", prerenderLabel: "pa" }));
    s = reducer(s, createWindow({ key: "b", label: "lb", prerenderLabel: "pb" }));
    expect(s.windows.la?.ordinal).toEqual(2);
    expect(s.windows.lb?.ordinal).toEqual(3);
    expect(s.nextOrdinal).toEqual(4);
  });

  it("should assign an ordinal when claiming a pre-rendered window", () => {
    const s = sliceState({
      [MAIN_WINDOW]: reserved(MAIN_WINDOW, { ordinal: 1 }),
      spare: prerender(),
    });
    const next = reducer(
      s,
      createWindow({ key: "a", label: "la", prerenderLabel: "pa" }),
    );
    expect(next.windows.spare?.key).toEqual("a");
    expect(next.windows.spare?.ordinal).toEqual(2);
    expect(next.nextOrdinal).toEqual(3);
  });

  describe("pre-rendering", () => {
    const sized = withMain({
      enablePrerender: true,
      defaultWindowProps: {
        size: { width: 400, height: 200 },
        minSize: { width: 100, height: 50 },
      },
    });

    it("should create a pre-render window from nested default window props", () => {
      const next = reducer(
        sized,
        createWindow({ key: "a", label: "la", prerenderLabel: "pa" }),
      );
      expect(next.windows.la?.reserved).toBe(true);
      expect(next.windows.pa).toEqual({
        ...prerender(),
        size: { width: 400, height: 200 },
        minSize: { width: 100, height: 50 },
      });
    });

    it("should leave the default window props unchanged", () => {
      const next = reducer(
        sized,
        createWindow({ key: "a", label: "la", prerenderLabel: "pa" }),
      );
      expect(next.config.defaultWindowProps).toEqual(sized.config.defaultWindowProps);
      expect(sized.config.defaultWindowProps.size).toEqual({ width: 400, height: 200 });
    });

    it("should create a new pre-render window after one is claimed", () => {
      let s = reducer(
        sized,
        createWindow({ key: "a", label: "la", prerenderLabel: "pa" }),
      );
      s = reducer(s, createWindow({ key: "b", label: "lb", prerenderLabel: "pb" }));
      expect(s.windows.pa?.key).toEqual("b");
      expect(s.windows.pa?.size).toEqual({ width: 400, height: 200 });
      expect(s.windows.pb).toEqual({
        ...prerender(),
        size: { width: 400, height: 200 },
        minSize: { width: 100, height: 50 },
      });
    });
  });

  // The middleware adds the label at runtime, so the action creator type leaves it out.
  const moveLa = { key: "a", label: "la", position: { x: 5, y: 6 } };

  it("should keep the position of an existing window that it focuses", () => {
    let s = noPrerender;
    s = reducer(s, createWindow({ key: "a", label: "la", prerenderLabel: "pa" }));
    s = reducer(s, setWindowPosition(moveLa));
    s = reducer(s, createWindow({ key: "a", label: "lx", prerenderLabel: "px" }));
    expect(s.windows.la?.position).toEqual({ x: 5, y: 6 });
  });

  it("should not center an existing window that it focuses", () => {
    let s = withMain({ defaultWindowProps: { size: { width: 400, height: 200 } } });
    s = reducer(s, createWindow({ key: "a", label: "la", prerenderLabel: "pa" }));
    s = reducer(s, setWindowPosition(moveLa));
    s = reducer(s, createWindow({ key: "a", label: "lx", prerenderLabel: "px" }));
    expect(s.windows.la?.position).toEqual({ x: 5, y: 6 });
  });

  it("should throw when a key names a label that has no window", () => {
    const s: SliceState = { ...noPrerender, keyLabels: { a: "la" } };
    expect(() =>
      reducer(s, createWindow({ key: "a", label: "lx", prerenderLabel: "px" })),
    ).toThrow("no window at la");
  });

  it("should not consume an ordinal when focusing an existing window", () => {
    let s = noPrerender;
    s = reducer(s, createWindow({ key: "a", label: "la", prerenderLabel: "pa" }));
    const before = s.nextOrdinal;
    s = reducer(s, createWindow({ key: "a", label: "lx", prerenderLabel: "px" }));
    expect(s.nextOrdinal).toEqual(before);
    expect(s.windows.la?.ordinal).toEqual(2);
  });
});

// A reducer edits an Immer draft, which is a proxy that deep.copy refuses.
describe("deep.copy inside a reducer", () => {
  const initial = { a: { b: 1 } };
  // jsdom swaps the global DOMException, so match the error by name.
  const cloneError = expect.objectContaining({ name: "DataCloneError" });

  it("should throw on a draft", () => {
    createNextState(initial, (draft) => {
      expect(() => deep.copy(draft)).toThrow(cloneError);
    });
  });

  it("should throw on a plain object that holds a child draft", () => {
    createNextState(initial, (draft) => {
      expect(() => deep.copy({ ...draft })).toThrow(cloneError);
    });
  });

  it("should copy a draft through current", () => {
    createNextState(initial, (draft) => {
      draft.a.b = 2;
      const copied = deep.copy(current(draft));
      expect(copied).toEqual({ a: { b: 2 } });
      expect(isDraft(copied)).toBe(false);
      expect(isDraft(copied.a)).toBe(false);
    });
  });
});

// Returns a main-window store, its runtime, and the label of its pre-rendered spare.
const withPrerender = async () => {
  const runtime = new MockRuntime<StoreState>(true, { key: MAIN_WINDOW });
  const store = await configureMockStore(runtime, { enablePrerender: true });
  const label = (): string | undefined =>
    Object.keys(store.getState().drift.windows).find((l) => l !== MAIN_WINDOW);
  await expect.poll(label).toBeDefined();
  return { store, runtime, label: label() ?? "" };
};

describe("assignLabel", () => {
  // Any window may open another one, and the one that dispatches is the one that
  // names it.
  it("should mint labels for a create dispatched outside the main window", async () => {
    const runtime = new MockRuntime<StoreState>(false, { key: "secondary" });
    const configured = configureMockStore(runtime);
    await expect.poll(() => runtime.emissions.length).toBeGreaterThan(0);
    runtime.subscribeCallback({
      state: { drift: sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }) },
      emitter: MAIN_WINDOW,
    });
    const store = await configured;
    const action = createWindow({ key: "a" });
    store.dispatch(action);
    const emitted = (): unknown =>
      runtime.emissions.find((e) => e.action?.type === action.type)?.action?.payload;
    await expect
      .poll(emitted)
      .toMatchObject({ label: expect.any(String), prerenderLabel: expect.any(String) });
  });

  it("should keep the labels an emitted create already carries", async () => {
    const runtime = new MockRuntime<StoreState>(true, { key: MAIN_WINDOW });
    const store = await configureMockStore(runtime);
    runtime.subscribeCallback({
      action: createWindow({ key: "a", label: "la", prerenderLabel: "pa" }),
      emitter: "b",
    });
    expect(store.getState().drift.windows.la?.key).toEqual("a");
  });

  it("should keep the pre-render label an emitted create carries", async () => {
    const { store, runtime } = await withPrerender();
    runtime.subscribeCallback({
      action: createWindow({ key: "a", label: "la", prerenderLabel: "pa" }),
      emitter: "b",
    });
    expect(store.getState().drift.windows.pa?.key).toEqual("prerender");
  });
});

describe("setWindowProps", () => {
  const withPrerender = (): SliceState =>
    sliceState({
      [MAIN_WINDOW]: reserved(MAIN_WINDOW, { ordinal: 1 }),
      pre: prerender(),
    });

  it("should ignore writes to an unreserved pre-rendered window", () => {
    const next = reducer(
      withPrerender(),
      runtimeProps({ label: "pre", visible: true }),
    );
    expect(next.windows.pre?.visible).toEqual(false);
  });

  it("should ignore runtime prop echoes on an unreserved window", () => {
    const next = reducer(
      withPrerender(),
      runtimeProps({ label: "pre", minimized: true }),
    );
    expect(mustWindow(next, "pre").minimized).toBeUndefined();
  });

  it("should apply props once the window is claimed", () => {
    let s = reducer(
      withPrerender(),
      createWindow({ key: "a", label: "la", prerenderLabel: "pa" }),
    );
    expect(s.windows.pre?.reserved).toEqual(true);
    expect(s.windows.pre?.visible).toEqual(true);
    s = reducer(s, runtimeProps({ label: "pre", position: { x: 5, y: 5 } }));
    expect(s.windows.pre?.position).toEqual({ x: 5, y: 5 });
  });
});

describe("focusWindow", () => {
  // A pre-render runs the whole app, so anything the app focuses on startup is
  // dispatched from there too, with the pre-render's own label.
  it("should leave an unreserved pre-rendered window hidden", async () => {
    const { store, label } = await withPrerender();
    store.dispatch(focusWindow({ key: label }));
    const win = mustWindow(store.getState().drift, label);
    expect(win.visible).toEqual(false);
    expect(win.focusCount).toEqual(0);
  });

  it("should raise a claimed window", async () => {
    const { store, label } = await withPrerender();
    store.dispatch(createWindow({ key: "a" }));
    store.dispatch(focusWindow({ key: "a" }));
    const win = mustWindow(store.getState().drift, label);
    expect(win.visible).toEqual(true);
    expect(win.focusCount).toEqual(2);
  });
});

describe("window prop setters", () => {
  const SIZE = { width: 300, height: 300 };
  const SETTERS: Array<[string, PayloadAction<{ key?: string }>]> = [
    ["setWindowPosition", setWindowPosition({ key: "gone", position: { x: 1, y: 1 } })],
    ["setWindowSize", setWindowSize({ key: "gone", size: SIZE })],
    ["setWindowMinSize", setWindowMinSize({ key: "gone", size: SIZE })],
    ["setWindowMaxSize", setWindowMaxSize({ key: "gone", size: SIZE })],
    ["setWindowTitle", setWindowTitle({ key: "gone", title: "t" })],
  ];

  SETTERS.forEach(([name, action]) =>
    it(`should ignore ${name} for a window that is already closed`, async () => {
      const store = await configureMockStore();
      const before = store.getState().drift;
      store.dispatch(action);
      expect(store.getState().drift).toEqual(before);
    }),
  );
});

describe("configureStore", () => {
  it("should keep the stored default window props when the caller omits them", async () => {
    const store = await configureMockStore(undefined, {
      preloadedState: {
        drift: {
          ...sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }),
          config: {
            ...ZERO_SLICE_STATE.config,
            defaultWindowProps: { size: { width: 400, height: 200 } },
          },
        },
      },
    });
    expect(store.getState().drift.config.defaultWindowProps).toEqual({
      size: { width: 400, height: 200 },
    });
  });
});

describe("restoreWindows", () => {
  it("should keep the live main window instead of the stored one", () => {
    const live = reserved(MAIN_WINDOW, {
      size: { width: 100, height: 100 },
      ordinal: 1,
    });
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: live }),
      sliceState({
        [MAIN_WINDOW]: reserved(MAIN_WINDOW, { size: { width: 900, height: 900 } }),
      }),
    );
    expect(next.windows[MAIN_WINDOW]).toEqual(live);
  });

  it("should replace the live secondary windows with the stored ones", () => {
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW), outgoing: reserved("old") }),
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW), incoming: reserved("new") }),
    );
    expect(next.windows.outgoing).toBeUndefined();
    expect(next.windows.incoming?.key).toEqual("new");
  });

  it("should zero the counters on restored windows", () => {
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }),
      sliceState({
        incoming: reserved("new", { focusCount: 3, centerCount: 2 }),
      }),
    );
    expect(next.windows.incoming).toMatchObject({ focusCount: 0, centerCount: 0 });
  });

  it("should drop how a restored window looked when its process ended", () => {
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }),
      sliceState({
        incoming: reserved("new", {
          stage: "reloading",
          minimized: true,
          fullscreen: true,
          focus: false,
          error: "stale",
        }),
      }),
    );
    expect(next.windows.incoming).toMatchObject({ stage: "creating" });
    expect(next.windows.incoming?.minimized).toBeUndefined();
    expect(next.windows.incoming?.fullscreen).toBeUndefined();
    expect(next.windows.incoming?.focus).toBeUndefined();
    expect(next.windows.incoming?.error).toBeUndefined();
  });

  it("should keep a restored window's geometry", () => {
    const geometry: Partial<WindowState> = {
      position: { x: 10, y: 20 },
      size: { width: 800, height: 600 },
      maximized: true,
    };
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }),
      sliceState({ incoming: reserved("new", { ...geometry, minimized: true }) }),
    );
    expect(next.windows.incoming).toMatchObject(geometry);
  });

  it("should keep unused pre-rendered windows out of the swap", () => {
    const spare = prerender();
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW), spare }),
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }),
    );
    expect(next.windows.spare).toEqual(spare);
    expect(next.labelKeys.spare).toBeUndefined();
    expect(next.keyLabels[spare.key]).toBeUndefined();
  });

  it("should rebuild the label maps from the merged windows", () => {
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW), outgoing: reserved("old") }),
      sliceState({ incoming: reserved("new") }),
    );
    expect(next.labelKeys).toEqual({ [MAIN_WINDOW]: MAIN_WINDOW, incoming: "new" });
    expect(next.keyLabels).toEqual({ [MAIN_WINDOW]: MAIN_WINDOW, new: "incoming" });
  });

  it("should carry the higher of the live and stored counters", () => {
    const main = () => reserved(MAIN_WINDOW, { ordinal: 1 });
    const current = { ...sliceState({ [MAIN_WINDOW]: main() }), nextOrdinal: 4 };
    const stored = { ...sliceState({ [MAIN_WINDOW]: main() }), nextOrdinal: 7 };
    expect(restoreWindows(current, stored).nextOrdinal).toEqual(7);
  });

  it("should raise the counter past every restored ordinal", () => {
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW, { ordinal: 1 }) }),
      sliceState({ incoming: reserved("new", { ordinal: 5 }) }),
    );
    expect(next.windows.incoming?.ordinal).toEqual(5);
    expect(next.nextOrdinal).toEqual(6);
  });

  it("should number restored windows persisted before ordinals existed", () => {
    const next = restoreWindows(
      sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW, { ordinal: 1 }) }),
      sliceState({ a: reserved("a"), b: reserved("b") }),
    );
    const assigned = [next.windows.a?.ordinal, next.windows.b?.ordinal];
    expect(assigned).toEqual([2, 3]);
    expect(next.nextOrdinal).toEqual(4);
  });

  it("should keep the live label and config", () => {
    const current: SliceState = {
      ...sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }),
      label: "live-label",
      config: { enablePrerender: false, debug: true, defaultWindowProps: {} },
    };
    const next = restoreWindows(current, {
      ...sliceState({ [MAIN_WINDOW]: reserved(MAIN_WINDOW) }),
      label: "stored-label",
      config: { enablePrerender: true, debug: false, defaultWindowProps: {} },
    });
    expect(next.label).toEqual("live-label");
    expect(next.config).toEqual(current.config);
  });
});
