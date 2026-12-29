// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type dimensions, xy } from "@synnaxlabs/x";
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

/**
 * The space in px between the cells and each of these edges of the container. It is
 * less than 0 where the cells go on past the edge.
 */
export interface FreeSpace {
  top: number;
  right: number;
  bottom: number;
}

export interface UseSurfaceProps extends Pick<
  State,
  "visible" | "rows" | "columns" | "hidden"
> {
  /** Centers the cells in the container, on each axis where they fit. */
  centered: boolean;
  /** The size of the cells, without the strips with the letters and the numbers. */
  size: dimensions.Dimensions;
  /** The size of those strips, in px. */
  inset: number;
  /** Called when the free space changes, and when a hidden table shows again. */
  onFreeSpaceChange?: (space: FreeSpace) => void;
}

export interface UseSurfaceReturn {
  /** The path of the table in the worker, for the cells below it. */
  path: readonly string[];
  /** Goes on the element that the canvas covers. */
  canvasRef: RefCallback<HTMLElement>;
  /** Where the table starts in its container. */
  offset: xy.XY;
  /** Goes on the element that scrolls the table. */
  onScroll: UIEventHandler<HTMLElement>;
  /** Goes on the table, which holds its place until the press ends. */
  onPointerDown: PointerEventHandler<HTMLElement>;
}

// The strips take no part, so the cells keep their place when the strips show or hide.
const center = (space: number, cells: number, inset: number): number =>
  Math.max(0, Math.floor((space - cells) / 2) - inset);

/** Places a table on the canvas, and tells the worker where its cells are. */
export const useSurface = ({
  visible,
  rows,
  columns,
  hidden,
  centered,
  size,
  inset,
  onFreeSpaceChange,
}: UseSurfaceProps): UseSurfaceReturn => {
  const { path, setState, subscribe, getSnapshot } = Aether.useLifecycle({
    type: table.Table.TYPE,
    schema: table.Table.stateZ,
    initialState: { region: box.ZERO, visible, rows, columns },
  });
  useEffect(() => setState((s) => ({ ...s, visible })), [visible]);
  useEffect(() => setState((s) => ({ ...s, hidden })), [hidden]);
  // Each cell sends its row and column in a layout effect, so their sizes go with it.
  useLayoutEffect(() => setState((s) => ({ ...s, rows, columns })), [rows, columns]);

  // The browser reports a size right before it paints. React renders a store change
  // before that paint and a state update after it, so state would draw a centered table
  // at the top left for one frame.
  const width = useSyncExternalStore(subscribe, () => box.width(getSnapshot().region));
  const height = useSyncExternalStore(subscribe, () =>
    box.height(getSnapshot().region),
  );
  const canvasRef = Canvas.useRegion((region) => setState((s) => ({ ...s, region })));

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
    () => setState((s) => ({ ...s, offset: { x: x + inset, y: y + inset } })),
    [x, y, inset],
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
    canvasRef,
    offset,
    onScroll: ({ currentTarget: { scrollLeft, scrollTop } }) =>
      setState((s) => ({ ...s, scroll: { x: scrollLeft, y: scrollTop } })),
    onPointerDown: handlePointerDown,
  };
};
