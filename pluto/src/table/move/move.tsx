// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { table } from "@synnaxlabs/client";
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
import { after } from "@/table/after";
import { useDrag } from "@/table/drag";
import { type CellFormat, formatOf } from "@/table/format";
import { Frozen } from "@/table/frozen";
import { Indicator } from "@/table/indicator";
import { Merge } from "@/table/merge";
import { transform } from "@/table/shift";
import { offsetOf, type Sized } from "@/table/sizing";

/** A move of rows or columns in progress. */
export interface Plan {
  /** Indices of the rows or columns being moved, ascending. */
  indices: number[];
  /** Where the moved ones start once they land, counted among the rest. */
  to: number;
  /** The merged cells once the moved ones land, in a table that has any. */
  merges?: Merge.Merges;
  /** The format of each cell once the moved ones land, in a table with merged cells. */
  formats?: ReadonlyMap<string, CellFormat>;
}

/** Where a move lands, and the merged cells and the formats after it. */
export interface Landing extends Omit<Plan, "indices"> {}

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
  /** @returns where a move lands, which can be beside the place it asks for. */
  land: (move: Plan) => Landing;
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
interface Held extends Landing {
  keys: string[];
}

const indicesOf = (items: Sized[], keys: string[]): number[] =>
  items.flatMap((item, i) => (keys.includes(item.key) ? [i] : []));

// resolve returns where the held items sit in items, or null when none are left.
const resolve = (items: Sized[], { keys, to, ...landing }: Held): Plan | null => {
  const indices = indicesOf(items, keys);
  if (indices.length === 0) return null;
  return { ...landing, indices, to: Math.min(to, items.length - indices.length) };
};

// placeAt returns where the moved items go when their leading edge sits at pos: the
// number of the rest whose midpoint, with the moved ones lifted out, lies before pos.
const placeAt = (sizes: number[], indices: number[], pos: number): number => {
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
  land,
  onMove,
}: UseDirectionProps): UseDirectionReturn => {
  const [held, setHeld] = useState<Held | null>(null);
  const itemsRef = useSyncedRef(items);
  const selectedRef = useSyncedRef(selected);
  const onMoveRef = useSyncedRef(onMove);
  const landRef = useSyncedRef(land);
  const heldRef = useRef<Held | null>(null);
  const pressedRef = useRef<{ key: string; keys: string[] }>({ key: "", keys: [] });
  // How far the pointer sits past the leading edge of the moved block.
  const grabRef = useRef(0);
  // Where the pointer last asked for, so a new place is worked out only once.
  const askedRef = useRef(0);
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
      const to = placeAt(sizes, indices, edge);
      askedRef.current = to;
      // Rows or columns with a gap close up at once, which can change a merged cell.
      heldRef.current = { keys, ...landRef.current({ indices, to }) };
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
      const asked = placeAt(sizes, move.indices, at[dir] - grabRef.current);
      if (asked === askedRef.current) return;
      askedRef.current = asked;
      const landing = landRef.current({ indices: move.indices, to: asked });
      if (landing.to === current.to) return;
      heldRef.current = { keys: current.keys, ...landing };
      setHeld(heldRef.current);
    },
    onEnd: () => {
      const last = end();
      const move = last == null ? null : resolve(itemsRef.current, last);
      if (move == null) return;
      // Another session can change the table after the last step of the drag.
      onMoveRef.current({ ...move, ...landRef.current(move) });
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
const steps = ({ indices, to }: Plan): Array<{ from: number; to: number }> => {
  const all = indices.map((from, k) => ({ from, to: to + k }));
  return [
    ...all.filter((s) => s.from < s.to).reverse(),
    ...all.filter((s) => s.from > s.to),
  ];
};

/** @returns the actions that make a move of the rows (y) or the columns (x). */
export const actionsOf = (
  { rows, columns }: Record<"rows" | "columns", { key: string }[]>,
  dir: direction.Direction,
  move: Plan,
): table.Action[] =>
  steps(move).map(({ from, to }) =>
    dir === "y"
      ? table.moveRow({ key: rows[from].key, to })
      : table.moveCol({ key: columns[from].key, to }),
  );

/**
 * @returns where a move lands: at the nearest place to the one it asks for that takes
 * no merged cell apart. Rows or columns with a gap close up, and then every place can
 * take one apart. Such a move lands where it asks to.
 */
export const landingOf = (
  t: table.Table,
  dir: direction.Direction,
  move: Plan,
): Landing => {
  if (Merge.mergesOf(t).size === 0) return { to: move.to };
  const { length } = dir === "y" ? t.rows : t.columns;
  const places = Array.from({ length: length - move.indices.length + 1 }, (_, i) => i);
  places.sort((a, b) => Math.abs(a - move.to) - Math.abs(b - move.to));
  const cuts = (to: number): boolean =>
    Merge.cuts(t, actionsOf(t, dir, { ...move, to }));
  const to = places.find((to) => !cuts(to)) ?? move.to;
  const next = after(t, Merge.settle(t, actionsOf(t, dir, { ...move, to })));
  const formats = new Map(
    formatOf(next).flatMap(({ cells }) => cells.map((cell) => [cell.key, cell])),
  );
  return { to, merges: Merge.mergesOf(next), formats };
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
