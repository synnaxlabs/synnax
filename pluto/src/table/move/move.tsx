// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { type direction, math, xy } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type PointerEvent,
  type ReactElement,
  type RefObject,
  useRef,
  useState,
} from "react";

import { CSS } from "@/css";
import { useDrag } from "@/table/drag";
import { Frozen } from "@/table/frozen";
import { Indicator } from "@/table/indicator";
import { transform } from "@/table/shift";
import { offsetOf, type Sized } from "@/table/sizing";

/** A move of rows or columns in progress. */
export interface Plan {
  /** Indices of the rows or columns being moved, ascending. */
  indices: number[];
  /** Where the moved ones start once they land, counted among the rest. */
  to: number;
}

/** A move, and how far it slides each row or column to show where it lands. */
export interface Preview extends Plan {
  shifts: number[];
}

export interface UseDirectionProps {
  /** x moves columns, y moves rows. */
  direction: direction.Direction;
  /** The rows or columns in display order. */
  items: Sized[];
  /** Keys of the selected rows or columns. A press on one moves them all. */
  selected: string[];
  /** The table element. Rows and columns start one indicator in from its corner. */
  ref: RefObject<HTMLElement | null>;
  /** The size of the first columns and rows that stay in view, in px. */
  frozen: xy.XY;
  /**
   * Called on release with the finished move, resolved against the latest items. Escape
   * and a lost pointer drop the move.
   */
  onMove: (move: Plan) => void;
}

export interface UseDirectionReturn {
  /** The move in progress against the latest items, or null between moves. */
  move: Preview | null;
  /** Handles a press on the indicator of the row or column with the given key. */
  press: (key: string, e: PointerEvent) => void;
  /** Reports, once, whether the latest press became a move. */
  consumeMoved: () => boolean;
}

// Held is a move by the keys of what it carries, so it survives the items changing
// under it.
interface Held {
  keys: string[];
  to: number;
}

const indicesOf = (items: Sized[], keys: string[]): number[] =>
  items.flatMap((item, i) => (keys.includes(item.key) ? [i] : []));

// resolve returns where the held items sit in items, or null when none are left.
const resolve = (items: Sized[], { keys, to }: Held): Plan | null => {
  const indices = indicesOf(items, keys);
  if (indices.length === 0) return null;
  return { indices, to: Math.min(to, items.length - indices.length) };
};

// landing returns where the moved items land when their leading edge sits at pos: the
// number of the rest whose midpoint, with the moved ones lifted out, lies before pos.
const landing = (sizes: number[], indices: number[], pos: number): number => {
  let to = 0;
  let edge = 0;
  for (const [i, size] of sizes.entries()) {
    if (indices.includes(i)) continue;
    if (pos <= edge + size / 2) break;
    edge += size;
    to++;
  }
  return to;
};

/**
 * Drives moving rows or columns by dragging an indicator. A press on a selected row or
 * column moves every selected one as a block, and a press elsewhere moves just that
 * one. A press that never passes the drag threshold stays a click. The move follows its
 * rows or columns by key, so another session changing the table during the drag never
 * moves the wrong ones.
 */
export const useDirection = ({
  direction: dir,
  items,
  selected,
  ref,
  frozen,
  onMove,
}: UseDirectionProps): UseDirectionReturn => {
  const [held, setHeld] = useState<Held | null>(null);
  const itemsRef = useSyncedRef(items);
  const selectedRef = useSyncedRef(selected);
  const onMoveRef = useSyncedRef(onMove);
  const heldRef = useRef<Held | null>(null);
  const pressedRef = useRef<{ key: string; keys: string[] }>({ key: "", keys: [] });
  // How far the pointer sits past the leading edge of the moved block.
  const grabRef = useRef(0);
  const movedRef = useRef(false);
  const end = (): Held | null => {
    const last = heldRef.current;
    heldRef.current = null;
    Cursor.clearGlobalStyle();
    setHeld(null);
    return last;
  };
  const startDrag = useDrag({
    ref,
    inset: Indicator.SIZE,
    frozen,
    direction: dir,
    onStart: (at: xy.XY) => {
      const items = itemsRef.current;
      const { key, keys } = pressedRef.current;
      const pressed = items.findIndex((item) => item.key === key);
      if (pressed === -1) return;
      movedRef.current = true;
      const sizes = items.map((item) => item.size);
      const indices = indicesOf(items, keys);
      const before = indices.filter((i) => i < pressed);
      const edge = offsetOf(sizes, pressed) - math.sum(before.map((i) => sizes[i]));
      grabRef.current = at[dir] - edge;
      heldRef.current = { keys, to: landing(sizes, indices, edge) };
      setHeld(heldRef.current);
      Cursor.setGlobalStyle("grabbing");
    },
    onMove: (at: xy.XY) => {
      const current = heldRef.current;
      if (current == null) return;
      const items = itemsRef.current;
      const move = resolve(items, current);
      if (move == null) return;
      const sizes = items.map((item) => item.size);
      const to = landing(sizes, move.indices, at[dir] - grabRef.current);
      if (to === current.to) return;
      heldRef.current = { keys: current.keys, to };
      setHeld(heldRef.current);
    },
    onEnd: () => {
      const last = end();
      const move = last == null ? null : resolve(itemsRef.current, last);
      if (move != null) onMoveRef.current(move);
    },
    onCancel: end,
  });
  const press = (key: string, e: PointerEvent) => {
    movedRef.current = false;
    const selected = selectedRef.current;
    pressedRef.current = { key, keys: selected.includes(key) ? selected : [key] };
    startDrag(e);
  };
  const consumeMoved = () => {
    const moved = movedRef.current;
    movedRef.current = false;
    return moved;
  };
  const plan = held == null ? null : resolve(items, held);
  const move = plan == null ? null : { ...plan, shifts: shifts(items, plan) };
  return { move, press, consumeMoved };
};

// order returns the indices of count rows or columns in the order that a move gives
// them: the moved ones close up into a block at their landing.
const order = (count: number, { indices, to }: Plan): number[] => {
  const rest = Array.from({ length: count }, (_, i) => i).filter(
    (i) => !indices.includes(i),
  );
  return [...rest.slice(0, to), ...indices, ...rest.slice(to)];
};

/** @returns the items in the order that a move in progress gives them. */
export const arrange = <T,>(items: T[], move: Plan | null): T[] =>
  move == null ? items : order(items.length, move).map((i) => items[i]);

/**
 * @returns how many rows or columns stay in view once a move in progress lands, of the
 * first ones that stay in view now.
 */
export const countAfter = (count: number, move: Plan | null): number =>
  move == null ? count : Frozen.countAfter(count, steps(move));

/** @returns the indices of the first count of total, in the order of the move. */
export const firstOf = (total: number, count: number, move: Plan | null): number[] =>
  arrange(
    Array.from({ length: total }, (_, i) => i),
    move,
  ).slice(0, count);

const shifts = (items: Array<{ size: number }>, move: Plan): number[] => {
  const sizes = items.map(({ size }) => size);
  const result = new Array<number>(sizes.length);
  let offset = 0;
  for (const i of order(sizes.length, move)) {
    result[i] = offset - offsetOf(sizes, i);
    offset += sizes[i];
  }
  return result;
};

/**
 * Returns the single moves that carry the moved rows or columns, kept in order, into
 * one block at their landing. Forward moves go last to first and backward moves first
 * to last, so no step shifts an index that a later step names.
 */
export const steps = ({ indices, to }: Plan): Array<{ from: number; to: number }> => {
  const all = indices.map((from, k) => ({ from, to: to + k }));
  return [
    ...all.filter((s) => s.from < s.to).reverse(),
    ...all.filter((s) => s.from > s.to),
  ];
};

export interface OverlayProps {
  direction: direction.Direction;
  move: Preview;
  sizes: number[];
  /** Size of the table along the other axis, without the indicator strip. */
  span: number;
  /** Where each row or column stays in view, if it does. */
  places?: Frozen.Places;
}

/**
 * Shades the moving rows or columns, sliding each into its landing slot. Positions are
 * relative to the table's top left corner.
 */
export const Overlay = ({
  direction: dir,
  move: { indices, shifts },
  sizes,
  span,
  places,
}: OverlayProps): ReactElement => {
  const length = Indicator.SIZE + span;
  return (
    <>
      {indices.map((i) => {
        const pos = Indicator.SIZE + offsetOf(sizes, i);
        const style: CSSProperties = {
          ...(dir === "y"
            ? { marginTop: pos, top: places?.[i], height: sizes[i], width: length }
            : { marginLeft: pos, left: places?.[i], width: sizes[i], height: length }),
          transform: transform(xy.construct(dir, shifts[i])),
        };
        return (
          <div key={i} className={CSS.BE("table-frame", "move-source")} style={style} />
        );
      })}
    </>
  );
};
