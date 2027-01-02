// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useResize } from "@synnaxlabs/lyra/hooks";
import {
  box,
  type destructor,
  type dimensions,
  type direction,
  xy,
} from "@synnaxlabs/x";
import {
  type PointerEventHandler,
  type RefCallback,
  type UIEventHandler,
  useEffect,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { table } from "@/table/aether";
import { Canvas } from "@/vis/canvas";

type State = z.infer<typeof table.Table.stateZ>;
type Methods = Aether.UseLifecycleReturn<
  typeof table.Table.stateZ,
  typeof table.Table.methodsZ
>["methods"];

/**
 * The space in px between the cells and each of these edges of the container. It is
 * less than 0 where the cells go on past the edge.
 */
export interface FreeSpace {
  top: number;
  right: number;
  bottom: number;
}

export interface UseSurfaceProps extends Pick<State, "visible" | "rows" | "columns"> {
  /** Centers the cells in the container, on each axis where they fit. */
  centered: boolean;
  /** The size of the cells, without the strips with the letters and the numbers. */
  size: dimensions.Dimensions;
  /** The size of those strips, in px. */
  inset: number;
  /** Called when the free space changes, and when a hidden table shows again. */
  onFreeSpaceChange?: (space: FreeSpace) => void;
}

/** How far a table is scrolled, for the few parts that follow each step of it. */
export interface ScrollSource {
  subscribe: (listener: () => void) => destructor.Destructor;
  get: () => xy.XY;
}

export interface UseSurfaceReturn {
  /** The path of the table in the worker, for the cells below it. */
  path: readonly string[];
  /** Goes on the container, which holds the element that scrolls. */
  containerRef: RefCallback<HTMLElement>;
  /** Goes on the element that scrolls the table. */
  scrollRef: RefCallback<HTMLElement>;
  /** The size of the container, or zero before it is measured. */
  view: dimensions.Dimensions;
  /** Where the table starts in its container. */
  offset: xy.XY;
  /**
   * The part of the cells to have on the page, from the first cell. It holds the view
   * and a margin round it, and moves in steps, so most scrolls render nothing.
   */
  zone: box.Box;
  /** Whether the table is scrolled past its first cells, on each axis. */
  scrolled: Record<direction.Direction, boolean>;
  scroll: ScrollSource;
  send: Aether.UseLifecycleReturn<typeof table.Table.stateZ>["setState"];
  /** Asks the worker for the values that cells draw, by the key of the cell. */
  requestTexts: Methods["texts"];
  /** Goes on the same element as {@link scrollRef}. */
  onScroll: UIEventHandler<HTMLElement>;
  /** Goes on the table, which holds its place until the press ends. */
  onPointerDown: PointerEventHandler<HTMLElement>;
}

// How far past the view the cells are on the page, and how far a scroll goes before the
// table renders the next ones, in px.
export const MARGIN = 160;
export const STEP = 80;

// The strips take no part, so the cells keep their place when the strips show or hide.
const center = (space: number, cells: number, inset: number): number =>
  Math.max(0, Math.floor((space - cells) / 2) - inset);

/** Places a table on the canvas, and tells the worker where its cells are. */
export const useSurface = ({
  visible,
  rows,
  columns,
  centered,
  size,
  inset,
  onFreeSpaceChange,
}: UseSurfaceProps): UseSurfaceReturn => {
  const { path, setState, methods, subscribe, getSnapshot } = Aether.useLifecycle({
    type: table.Table.TYPE,
    schema: table.Table.stateZ,
    methods: table.Table.methodsZ,
    initialState: { region: box.ZERO, visible, rows, columns },
  });
  useEffect(() => setState((s) => ({ ...s, visible })), [visible]);
  // Each cell sends its row and column in a layout effect, so their sizes go with it.
  useLayoutEffect(() => setState((s) => ({ ...s, rows, columns })), [rows, columns]);

  // The browser reports a size right before it paints. React renders a store change
  // before that paint and a state update after it, so state would draw a centered table
  // at the top left for one frame.
  const width = useSyncExternalStore(subscribe, () => getSnapshot().container.width);
  const height = useSyncExternalStore(subscribe, () => getSnapshot().container.height);
  // The layout keeps to the container, whose size no scroll bar changes. A bar that it
  // shows would otherwise change the layout again. Each box has its own observer: with
  // one for both, a bar that the new layout shows or hides is a ResizeObserver loop.
  const containerRef = useResize((b) =>
    setState((s) => ({ ...s, container: box.dims(b) })),
  );
  // No cell shows under a scroll bar, so the canvas draws none there.
  const scrollRef = Canvas.useRegion((region) => setState((s) => ({ ...s, region })), {
    inner: true,
  });

  const live = centered
    ? { x: center(width, size.width, inset), y: center(height, size.height, inset) }
    : xy.ZERO;
  // A live offset would slide a dragged edge out from under the cursor.
  const [held, setHeld] = useState<xy.XY | null>(null);
  const handlePointerDown = (): void => {
    if (!centered) return;
    setHeld(live);
    const listening = new AbortController();
    const release = (): void => {
      listening.abort();
      setHeld(null);
    };
    window.addEventListener("pointerup", release, { signal: listening.signal });
    window.addEventListener("pointercancel", release, { signal: listening.signal });
  };
  const offset = centered ? (held ?? live) : xy.ZERO;
  const { x, y } = offset;
  // The canvas moves the whole table, so a new offset renders no cell again.
  useLayoutEffect(
    () => setState((s) => ({ ...s, inset, offset: { x: x + inset, y: y + inset } })),
    [x, y, inset],
  );
  const isPast = (dir: direction.Direction) => (): boolean =>
    getSnapshot().scroll[dir] > offset[dir];
  const scrolled = {
    x: useSyncExternalStore(subscribe, isPast("x")),
    y: useSyncExternalStore(subscribe, isPast("y")),
  };

  // Where the table was scrolled at the last step of the zone.
  const [near, setNear] = useState(xy.ZERO);
  const zone = box.construct(
    { x: near.x - x - inset - MARGIN, y: near.y - y - inset - MARGIN },
    { width: width + 2 * MARGIN, height: height + 2 * MARGIN },
  );

  const top = y + inset;
  const right = width - x - inset - size.width;
  const bottom = height - y - inset - size.height;
  const isMeasured = visible && width > 0;
  useLayoutEffect(() => {
    if (isMeasured) onFreeSpaceChange?.({ top, right, bottom });
  }, [isMeasured, top, right, bottom, onFreeSpaceChange]);

  return {
    path,
    containerRef,
    scrollRef,
    view: { width, height },
    offset,
    scroll: { subscribe, get: () => getSnapshot().scroll },
    scrolled,
    send: setState,
    requestTexts: methods.texts,
    zone,
    onScroll: ({ currentTarget: { scrollLeft, scrollTop } }) => {
      const next = { x: scrollLeft, y: scrollTop };
      setState((s) => ({ ...s, scroll: next }));
      if (Math.abs(next.x - near.x) > STEP || Math.abs(next.y - near.y) > STEP)
        setNear(next);
    },
    onPointerDown: handlePointerDown,
  };
};

export interface UseSyncShownProps extends Pick<State, "hidden" | "frozen"> {
  send: UseSurfaceReturn["send"];
}

/** Tells the worker which cells of a table hide, and which ones stay in view. */
export const useSyncShown = ({ send, hidden, frozen }: UseSyncShownProps): void => {
  useEffect(() => send((s) => ({ ...s, hidden })), [send, hidden]);
  const { x, y } = frozen;
  useLayoutEffect(() => send((s) => ({ ...s, frozen: { x, y } })), [send, x, y]);
};
