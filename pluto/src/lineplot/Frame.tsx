// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/lineplot/Frame.css";

import type {
  color as clientColor,
  lineplot as lineplotClient,
} from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import {
  useCombinedRefs,
  useEffectCompare,
  useSyncedRef,
} from "@synnaxlabs/lyra/hooks";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Status } from "@synnaxlabs/lyra/status";
import {
  bounds,
  box,
  type color,
  type CrudeTimeSpan,
  deep,
  type destructor,
  direction,
  location,
  sync,
  xy,
  zod,
} from "@synnaxlabs/x";
import {
  type CSSProperties,
  type DetailedHTMLProps,
  type HTMLAttributes,
  type PointerEvent,
  type PropsWithChildren,
  type ReactElement,
  type Ref,
  type RefCallback,
  type RefObject,
  useEffect,
  useImperativeHandle,
  useRef,
  useState,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { lineplot } from "@/lineplot/aether";
import type { Viewport } from "@/viewport";
import { Canvas } from "@/vis/canvas";
import { grid } from "@/vis/grid";

type HTMLDivProps = DetailedHTMLProps<HTMLAttributes<HTMLDivElement>, HTMLDivElement>;

/**
 * A region of the plot frame. An entry with no size is the track of an axis or a range
 * strip, which the plot sizes. An entry with a size sits outside those tracks.
 */
export interface GridEntry extends Omit<grid.Region, "size"> {
  size?: number;
}

export interface ContextValue {
  setGridEntry: (meta: GridEntry) => void;
  removeGridEntry: (key: string) => void;
  setLine: (meta: LineSpec) => void;
  removeLine: (key: string) => void;
  lines: LineSpec[];
  setViewport: (viewport: Viewport.UseEvent) => void;
  /** Resets the viewport to a view, such as one from FrameRef.getPersistedView. */
  openView: (view: lineplot.PersistedView) => void;
  /** Sends the pointer over the element to the plot and its tools. */
  pointerRef: RefCallback<HTMLElement>;
  viewportElement: HTMLElement | null;
  setViewportElement: (element: HTMLElement | null) => void;
  /** The root element of the plot, which holds the axes and the title too. */
  frameRef: RefObject<HTMLDivElement | null>;
  addViewportHandler: (handler: Viewport.UseHandler) => destructor.Destructor;
  /**
   * Zooms the x axis to the decimal bounds x, shows the full y range, and pauses the
   * plot. A second call with the same key returns to the view and pause state from
   * before the first call, unless the view changed between them. Calls nest, so each
   * one returns one level.
   */
  toggleZoom: (key: string, x: bounds.Bounds) => void;
  /** The key of the last toggleZoom call that the view still shows, or null. */
  zoomedKey: string | null;
  /** True while x1 shows a break, open or closed. */
  breaksShown: boolean;
  /**
   * Calls act with what the plot drew on top under the last press, once the plot
   * answers, so a click acts on the hit of its own press. The click takes the answer:
   * a second call before the next press gets null.
   */
  whenPicked: (act: (picked: lineplot.Picked | null) => void) => void;
  /**
   * Opens or closes the break of the gap of x1 that starts at lower, with the same
   * times kept in view.
   */
  toggleBreak: (lower: number) => void;
  /**
   * Opens the break of the gap of x1 that starts at lower, with the same times kept in
   * view. A click on the plot uses it, as it never closes a gap.
   */
  openBreak: (lower: number) => void;
  /** Closes every break of x1, with the view left as it is. */
  closeBreaks: () => void;
  /**
   * Resolves to the x bounds of the segment of x1 at x, in the decimal space of the
   * view, so that a select drag that starts there stops at its seams.
   */
  selectBound: (x: number) => Promise<bounds.Bounds>;
}

const [Context, useContext] = context.create<ContextValue>({
  displayName: "LinePlot.Context",
  providerName: "LinePlot.Frame",
});

export interface FetchContextValue {
  loading: boolean;
  fetching: boolean;
  loadingMessage?: string;
}

// Fetch state changes on every pan and zoom, so it has a context of its own.
const [FetchContext, useFetchContext] = context.create<FetchContextValue>({
  displayName: "LinePlot.FetchContext",
  providerName: "LinePlot.Frame",
});

export { useContext, useFetchContext };

export const useViewport = (handle: Viewport.UseHandler, component: string): void => {
  const { addViewportHandler } = useContext(component);
  useEffect(() => addViewportHandler(handle), [addViewportHandler, handle]);
};

export const useGridEntry = (meta: GridEntry, component: string): CSSProperties => {
  const { setGridEntry, removeGridEntry } = useContext(component);
  const { key } = meta;
  useEffectCompare(
    () => {
      zod.parse(location.outerZ, meta.loc, { label: "axis location" });
      setGridEntry(meta);
    },
    ([a], [b]) => deep.equal(a, b),
    [meta],
  );
  useEffect(() => () => removeGridEntry(key), []);
  const dir = direction.swap(location.direction(meta.loc));
  const gridArea =
    dir === "x"
      ? `axis-start-${key} / plot-start / axis-end-${key} / plot-end`
      : `plot-start / axis-start-${key} / plot-end / axis-end-${key}`;
  return { gridArea };
};

export interface LineSpec {
  key: string;
  legendGroup: string;
  color: color.Crude;
  /** The stored color of the line. Absent when the theme picks its color. */
  pickedColor?: clientColor.Ref;
  label: string;
  visible: boolean;
  /** The y axis of the line. */
  axis?: lineplotClient.AxisKey;
}

/** Ref handle exposed by Frame for imperative access */
export interface FrameRef {
  /**
   * Returns, for each x axis, the values that a span of decimal positions across the
   * home view holds. On a relative x axis the values are spans from zero.
   */
  getXBounds: (positions: bounds.Bounds) => Promise<lineplot.AxesBounds>;
  /**
   * Returns, for each x axis, the decimal positions across the home view of a span of
   * values. It is the inverse of getXBounds.
   */
  getXPositions: (values: bounds.Bounds) => Promise<lineplot.AxesBounds>;
  /**
   * Returns the view that shows a viewport of onViewportChange after a new mount. Store
   * that view, as the space of a viewport lasts only as long as the plot is mounted.
   */
  getPersistedView: (viewport: box.Box) => Promise<lineplot.PersistedView>;
  /**
   * Returns whether the plot shows a selection box now. onViewportChange can report the
   * end of a selection later, as a click first asks the plot what it hit.
   */
  hasSelection: () => boolean;
  /** Zooms to x, in decimal space, like ContextValue.toggleZoom. */
  toggleZoom: ContextValue["toggleZoom"];
  /** Opens or closes every break of x1, with the same times kept in view. */
  setAllBreaks: (open: boolean) => void;
}

type LineState = LineSpec[];

interface SavedView {
  key: string;
  viewport: box.Box;
  hold: boolean;
  yFrame: number;
}

const changesView = ({ mode, stage }: Viewport.UseEvent): boolean =>
  (mode === "pan" && stage !== "start") ||
  mode === "zoom" ||
  (mode === "zoomReset" && stage === "start");

/** The open breaks after a break change, and the view and the selection it leaves. */
export type OpenBreaksChange = Omit<lineplot.BreaksChange, "held">;

const NO_BREAKS: lineplot.BreakCounts = { open: 0, closed: 0 };

export interface FrameProps
  extends
    PropsWithChildren,
    Partial<
      Pick<
        z.input<typeof lineplot.linePlotStateZ>,
        "clearOverScan" | "hold" | "visible" | "breaksHidden"
      >
    >,
    Omit<HTMLDivProps, "ref">,
    Aether.ComponentProps {
  resizeDebounce?: CrudeTimeSpan;
  onHold?: (hold: boolean) => void;
  loadingMessage?: string;
  ref?: Ref<FrameRef>;
  /**
   * The plot's viewport. toggleZoom moves it to each view it sets, and a change of hold
   * from true to false resets it.
   */
  viewportRef?: RefObject<Viewport.UseRefValue | null>;
  /** Called with the key that toggleZoom zoomed to, or null when the plot zooms out. */
  onZoomedChange?: (key: string | null) => void;
  /** Called with each change of the view and the selection by the viewport. */
  onViewportChange?: Viewport.UseHandler;
  /**
   * Called when the number of open or of closed breaks of x1 changes. It counts them
   * while they are hidden too.
   */
  onBreakCountsChange?: (breaks: lineplot.BreakCounts) => void;
  /** The open breaks of x1 when the plot mounts, as the lower bounds of their gaps. */
  initialOpenBreaks?: number[];
  /** Called after each change of the open breaks. */
  onOpenBreaksChange?: (change: OpenBreaksChange) => void;
  /**
   * Whether the plot sends the pointer over its viewport to the tools that read it,
   * such as the tooltip and Measure. Set it to false when no such tool is mounted, so a
   * move over the viewport posts nothing to the worker and draws nothing. The range
   * strip sends its own pointer either way. Defaults to true.
   */
  tracksPointer?: boolean;
}

export const Frame = ({
  aetherKey,
  style,
  resizeDebounce: debounce = 0,
  clearOverScan = xy.ZERO,
  children,
  hold = false,
  onHold,
  visible = true,
  breaksHidden = false,
  loadingMessage,
  ref,
  viewportRef,
  onZoomedChange,
  onViewportChange,
  onBreakCountsChange,
  initialOpenBreaks = [],
  onOpenBreaksChange,
  tracksPointer = true,
  onPointerDown,
  ...rest
}: FrameProps): ReactElement => {
  const [lines, setLines] = useState<LineState>([]);
  const [viewportElement, setViewportElement] = useState<HTMLElement | null>(null);

  const memoProps = useMemoDeepEqual({ clearOverScan, hold, visible, breaksHidden });

  const [{ path }, state, setState, methods] = Aether.use({
    aetherKey,
    type: lineplot.LinePlot.TYPE,
    schema: lineplot.linePlotStateZ,
    initialState: {
      container: box.ZERO,
      viewport: box.DECIMAL,
      openBreaks: initialOpenBreaks,
      ...memoProps,
    },
    methods: lineplot.linePlotMethodsZ,
    onAetherChange: ({ breaks: next }) => {
      const { open, closed } = state.breaks;
      if (next.open !== open || next.closed !== closed) onBreakCountsChange?.(next);
    },
  });
  const { tracks, loading, fetching, breaks, openBreaks } = state;
  const [entries, setEntries] = useState<Record<string, GridEntry>>({});
  const [region, setRegion] = useState<box.Box>(box.ZERO);

  // One resize handler serves the container and the plotting region. The container
  // resizes only when the plotting region does, so this saves an observer.
  const reportedRef = useRef<box.Box>(box.ZERO);
  const handleResize = (next: box.Box) => {
    reportedRef.current = next;
    if (visible) setRegion(next);
  };
  // A resize while hidden reports no new box when the plot shows. A hidden plot with no
  // area resizes again when it shows.
  useEffect(() => {
    if (visible && !box.areaIsZero(reportedRef.current)) setRegion(reportedRef.current);
  }, [visible]);

  // The plot sizes the tracks inside the container: the frame less the entries that
  // main sizes, such as the title.
  const container = containerOf(region, entries);
  useEffectCompare(
    () => setState((prev) => ({ ...prev, container })),
    ([a], [b]) => box.equals(a, b),
    [container],
  );

  const regionRef = Canvas.useRegion(handleResize, { debounce });
  const frameRef = useRef<HTMLDivElement | null>(null);
  const combinedRef = useCombinedRefs(regionRef, frameRef);
  // Hidden breaks count only for onBreakCountsChange: no click or drag meets them.
  const shownBreaks = breaksHidden ? NO_BREAKS : breaks;
  const pointerRef = Canvas.usePointer(path, tracksPointer);
  const toCanvas = Canvas.useToCanvas();

  // The newest view the frame set, for code that resumes after an await.
  const appliedRef = useRef<box.Box>(box.DECIMAL);
  // The y frame of that view (see LinePlot state), and the count of the frames made.
  const yFrameRef = useRef(0);
  const yFramesRef = useRef(0);
  const holdRef = useRef(hold);
  const holdPropRef = useRef(hold);

  useEffect(() => {
    // A release from toggleZoom already cleared holdRef and keeps the view it restored.
    const released = holdPropRef.current && !memoProps.hold && holdRef.current;
    holdPropRef.current = memoProps.hold;
    holdRef.current = memoProps.hold;
    setState((prev) => ({ ...prev, ...memoProps }));
    if (released) viewportRef?.current?.reset();
  }, [memoProps]);

  const viewportHandlers = useRef<Map<Viewport.UseHandler, null>>(new Map());

  const addViewportHandler = (handler: Viewport.UseHandler) => {
    viewportHandlers.current.set(handler, null);
    return () => viewportHandlers.current.delete(handler);
  };

  const zoomHistory = useRef<SavedView[]>([]);
  const [zoomedKey, setZoomedKeyState] = useState<string | null>(null);
  const setZoomedKey = (key: string | null) => {
    setZoomedKeyState(key);
    onZoomedChange?.(key);
  };

  const applyViewport = (
    args: Viewport.UseEvent,
    reset = false,
    open: lineplot.HeldView | null = null,
  ) => {
    if (changesView(args)) {
      appliedRef.current = args.box;
      setState((prev) => ({
        ...prev,
        viewport: args.box,
        ...(reset ? { resets: prev.resets + 1, open } : {}),
      }));
    }
    viewportHandlers.current.forEach((_, handler) => handler(args));
  };

  const handleError = Status.useErrorHandler();
  const handleAsyncError = Status.useAsyncErrorHandler();
  const shownBreaksRef = useSyncedRef(shownBreaks);
  const openBreaksRef = useSyncedRef(openBreaks);
  // What the plot drew on top under the last press, which the click after it takes.
  const pickedRef = useRef<Promise<lineplot.Picked | null> | null>(null);
  // The selection the plot last reported, so a break change can map it.
  const selectionRef = useRef<box.Box>(box.ZERO);
  // Break changes run one at a time, so each starts from the open breaks of the last.
  const [breaksMu] = useState(() => sync.createMutex({}));

  // applyBreaks applies a break action and maps the zoom history and the selection
  // through time, and the view too when moveView is set. It resolves to false when the
  // action changes nothing.
  const applyBreaks = (
    action: lineplot.BreakAction,
    moveView: boolean,
  ): Promise<boolean> =>
    breaksMu.runExclusive(async () => await changeBreaks(action, moveView));

  // requestBreaks asks the plot for the change of an action. A view set while the
  // change loads maps again to the same open breaks.
  const requestBreaks = async (action: lineplot.BreakAction) => {
    const history = zoomHistory.current;
    const selection = selectionRef.current;
    const viewport = appliedRef.current;
    const change = await methods.getBreakChange({
      action,
      viewport,
      held: history.map((v) => v.viewport),
      selection,
    });
    if (change == null || appliedRef.current === viewport)
      return { change, history, selection };
    return await requestBreaks({ variant: "set", open: change.openBreaks });
  };

  const changeBreaks = async (
    action: lineplot.BreakAction,
    moveView: boolean,
  ): Promise<boolean> => {
    const { change, history, selection } = await requestBreaks(action);
    if (change == null) return false;
    // The view moves in the same update, as its box holds the same times only with the
    // new breaks.
    setState((prev) => ({
      ...prev,
      openBreaks: change.openBreaks,
      viewport: moveView ? change.viewport : prev.viewport,
    }));
    if (zoomHistory.current === history)
      zoomHistory.current = history.map((v, i) => ({ ...v, viewport: change.held[i] }));
    // A selection made during the await holds its own times.
    if (selectionRef.current === selection && !box.areaIsZero(selection))
      selectionRef.current = change.selection;
    if (moveView) {
      viewportRef?.current?.sync(change.viewport, selectionRef.current);
      applyViewport({
        box: change.viewport,
        mode: "zoom",
        cursor: xy.ZERO,
        stage: "end",
      });
    }
    onOpenBreaksChange?.({
      openBreaks: change.openBreaks,
      viewport: appliedRef.current,
      selection: selectionRef.current,
    });
    return true;
  };

  const toggleBreak: ContextValue["toggleBreak"] = (lower) => {
    handleError(async () => {
      await applyBreaks({ variant: "toggle", lower }, true);
    }, "Failed to open or close a break");
  };

  const openBreak: ContextValue["openBreak"] = (lower) => {
    handleError(async () => {
      await applyBreaks({ variant: "open", lower }, true);
    }, "Failed to open a break");
  };

  const closeBreaks = () => {
    // A change in flight can open a break, so the close waits for it.
    if (openBreaksRef.current.length === 0 && !breaksMu.isLocked()) return;
    handleError(async () => {
      await applyBreaks({ variant: "all", open: false }, false);
    }, "Failed to close breaks");
  };

  const setAllBreaks = (open: boolean) =>
    handleError(
      async () => {
        await applyBreaks({ variant: "all", open }, true);
      },
      `Failed to ${open ? "open" : "close"} breaks`,
    );

  // selectBound reports a failed read of the seams and leaves the drag unbounded.
  const selectBound = async (x: number): Promise<bounds.Bounds> => {
    if (shownBreaksRef.current.closed === 0) return bounds.INFINITE;
    let seams: number[] = [];
    await handleAsyncError(async () => {
      seams = await methods.getSeams();
    }, "Failed to find the breaks of the plot");
    return {
      lower: seams.findLast((s) => s <= x) ?? -Infinity,
      upper: seams.find((s) => s > x) ?? Infinity,
    };
  };

  const dispatchViewport = (
    args: Viewport.UseEvent,
    open: lineplot.HeldView | null = null,
  ) => {
    if (changesView(args) && zoomHistory.current.length > 0) {
      zoomHistory.current = [];
      setZoomedKey(null);
    }
    if (args.mode === "select" && args.stage === "end") selectionRef.current = args.box;
    // Any other finished event, a click or a cancel too, dismisses the selection.
    else if (changesView(args) || args.stage === "end") selectionRef.current = box.ZERO;
    if (args.mode === "zoomReset") closeBreaks();
    // A zoom that starts is the initial view of the viewport. A gesture only ends one.
    const reset = args.mode === "zoomReset" || args.stage === "start";
    applyViewport(args, reset, open);
    onViewportChange?.(args);
  };

  const openView: ContextValue["openView"] = (view) =>
    dispatchViewport(
      {
        box: lineplot.viewportOf(view),
        mode: "zoom",
        cursor: xy.ZERO,
        stage: "start",
      },
      lineplot.heldOf(view),
    );

  const handlePointerDown = (e: PointerEvent<HTMLDivElement>) => {
    onPointerDown?.(e);
    // Only the primary pointer makes a click, with any button: the viewport takes a
    // middle click too.
    if (!e.isPrimary) return;
    const picked = methods.pick(toCanvas(xy.construct(e)));
    // A press that no click takes, such as the start of a drag, leaves its answer
    // unread. A click reports a failure of its own.
    picked.catch(() => {});
    pickedRef.current = picked;
  };

  const takePicked = (): Promise<lineplot.Picked | null> => {
    const picked = pickedRef.current ?? Promise.resolve(null);
    pickedRef.current = null;
    return picked;
  };

  const whenPicked: ContextValue["whenPicked"] = (act) => {
    handleError(async () => {
      act(await takePicked());
    }, "Failed to find what the click landed on");
  };

  // A click on a closed break opens it and goes no further.
  const setViewport: Viewport.UseHandler = (args) => {
    if (args.mode !== "click" || shownBreaksRef.current.closed === 0)
      return dispatchViewport(args);
    handleError(async () => {
      const picked = await takePicked();
      const opened =
        picked?.variant === "break" &&
        (await applyBreaks({ variant: "open", lower: picked.lower }, true));
      if (!opened) dispatchViewport(args);
    }, "Failed to open a break");
  };

  const setGridEntry = (meta: GridEntry) =>
    setEntries((prev) => ({ ...prev, [meta.key]: meta }));

  const removeGridEntry = (key: string) =>
    setEntries((prev) => {
      const next = { ...prev };
      delete next[key];
      return next;
    });

  const setLine = (meta: LineSpec) => {
    setLines((prev) => [...prev.filter(({ key }) => key !== meta.key), meta]);
  };

  const removeLine = (key: string) =>
    setLines((prev) => prev.filter(({ key: k }) => k !== key));

  const cssGrid = buildPlotGrid(sizeEntries(entries, tracks));

  const frameStyle = { ...style, ...cssGrid };

  const setHold = (hold: boolean) => {
    holdRef.current = hold;
    setState((prev) => ({ ...prev, hold }));
    onHold?.(hold);
  };

  const toggleZoom = (key: string, x: bounds.Bounds) => {
    const history = zoomHistory.current;
    const back = history.at(-1)?.key === key ? history.pop() : undefined;
    if (back == null)
      history.push({
        key,
        viewport: appliedRef.current,
        hold: holdRef.current,
        yFrame: yFrameRef.current,
      });
    setZoomedKey(history.at(-1)?.key ?? null);
    const next =
      back?.viewport ??
      box.reRoot(
        box.construct({ x: x.lower, y: 0 }, { x: x.upper, y: 1 }),
        box.DECIMAL.root,
      );
    viewportRef?.current?.sync(next, selectionRef.current);
    const yFrame = back?.yFrame ?? ++yFramesRef.current;
    yFrameRef.current = yFrame;
    setState((prev) => ({ ...prev, yFrame }));
    applyViewport({ box: next, mode: "zoom", cursor: xy.ZERO, stage: "start" });
    setHold(back?.hold ?? true);
  };
  const toggleZoomRef = useSyncedRef(toggleZoom);
  const setAllBreaksRef = useSyncedRef(setAllBreaks);
  useImperativeHandle(
    ref,
    () => ({
      getXBounds: methods.getXBounds,
      getXPositions: methods.getXPositions,
      getPersistedView: methods.getPersistedView,
      hasSelection: () => viewportRef?.current?.masked() ?? false,
      toggleZoom: (key, x) => toggleZoomRef.current(key, x),
      setAllBreaks: (open) => setAllBreaksRef.current(open),
    }),
    [methods.getXBounds, methods.getXPositions, methods.getPersistedView],
  );

  const contextValue: ContextValue = {
    lines,
    setGridEntry,
    removeGridEntry,
    setLine,
    removeLine,
    setViewport,
    openView,
    pointerRef,
    viewportElement,
    setViewportElement,
    frameRef,
    addViewportHandler,
    toggleZoom,
    zoomedKey,
    breaksShown: shownBreaks.open + shownBreaks.closed > 0,
    whenPicked,
    toggleBreak,
    openBreak,
    closeBreaks,
    selectBound,
  };

  const fetchContextValue: FetchContextValue = { loading, fetching, loadingMessage };

  return (
    <div
      className={CSS.B("line-plot")}
      style={frameStyle}
      ref={combinedRef}
      onPointerDown={handlePointerDown}
      {...rest}
    >
      <Context value={contextValue}>
        <FetchContext value={fetchContextValue}>
          <Aether.Composite path={path}>{children}</Aether.Composite>
        </FetchContext>
      </Context>
    </div>
  );
};

// containerOf returns the box inside the entries of the frame that main sizes.
const containerOf = (frame: box.Box, entries: Record<string, GridEntry>): box.Box => {
  if (box.areaIsZero(frame)) return box.ZERO;
  const sized: grid.Grid = {};
  Object.values(entries).forEach(({ size, ...rest }) => {
    if (size != null) sized[rest.key] = { ...rest, size };
  });
  return grid.visualizationBox(sized, frame);
};

// sizeEntries returns the regions of the frame: each entry with its size, or with the
// size of its track. The tracks come first, in the order that the plot placed them, so
// main and the plot order the tracks on one side the same way.
const sizeEntries = (
  entries: Record<string, GridEntry>,
  tracks: lineplot.frame.Tracks,
): grid.Grid => {
  const g: grid.Grid = {};
  const add = (e: GridEntry | undefined): void => {
    if (e == null || e.key in g) return;
    g[e.key] = { ...e, size: e.size ?? tracks[e.key]?.size ?? 0 };
  };
  Object.keys(tracks).forEach((key) => add(entries[key]));
  Object.values(entries).forEach(add);
  return g;
};

const regionsSize = (loc: location.Outer, g: grid.Grid): string =>
  `${grid.regions(loc, g).reduce((total, { size }) => total + size, 0)}px`;

const buildPlotGrid = (g: grid.Grid): CSSProperties & Record<`--${string}`, string> => {
  const b = CSS.newGridBuilder();
  grid
    .regions("top", g)
    .forEach(({ key, size }) => b.row(`axis-start-${key}`, `axis-end-${key}`, size));
  b.row("plot-start", "plot-end", "minmax(0, 1fr)");
  grid
    .regions("bottom", g)
    .reverse()
    .forEach(({ key, size }) => b.row(`axis-start-${key}`, `axis-end-${key}`, size));
  grid
    .regions("left", g)
    .forEach(({ key, size }) => b.col(`axis-start-${key}`, `axis-end-${key}`, size));
  b.col("plot-start", "plot-end", "minmax(0, 1fr)");
  grid
    .regions("right", g)
    .reverse()
    .forEach(({ key, size }) => b.col(`axis-start-${key}`, `axis-end-${key}`, size));
  // The sizes of the regions on each side, for styles that reach past the plot.
  return {
    ...b.build(),
    "--pluto-line-plot-top": regionsSize("top", g),
    "--pluto-line-plot-bottom": regionsSize("bottom", g),
    "--pluto-line-plot-left": regionsSize("left", g),
    "--pluto-line-plot-right": regionsSize("right", g),
  };
};
