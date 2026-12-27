// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { unique } from "@synnaxlabs/x";
import { type RefObject, useState } from "react";

import { Group } from "@/schematic/group";
import { Node } from "@/schematic/node";
import {
  useAllEdges,
  useExistingKeys,
  useParentOf,
  useRead,
  useReadConfig,
} from "@/schematic/queries";
import { sameKind } from "@/schematic/select/select";

/** Click is a click with no drag on the canvas. */
export interface Click {
  /** item is what the click landed on, or null on empty canvas. */
  item: string | null;
  shift: boolean;
  /** inBox is whether the click landed in the box around a selection. */
  inBox: boolean;
  /** before holds the keys that were selected when the press began. */
  before: readonly string[];
}

/** Selection holds what a person selects on the canvas, and how a press changes it. */
export interface Selection {
  /** keys holds the selected keys. An undo or another person can remove an item that
   * the caller still selects, so it holds only what the schematic has. */
  keys: string[];
  /** ref holds the selected keys, for a handler to read when it runs. */
  ref: RefObject<string[]>;
  /**
   * focus is the group that a person is inside after a double-click on one of its
   * members, or null. It holds only while the selection stays inside the group.
   */
  focus: string | null;
  /** several is whether more than one of the selected items acts alone. */
  several: boolean;
  /**
   * select selects the keys and the lines that their groups hold, and returns what it
   * selects. It keeps the focus unless the caller gives another.
   */
  select: (keys: string[], focus?: string | null) => string[];
  /** press selects what a press on the keys takes: the whole group of each member. */
  press: (keys: string[]) => void;
  /** click takes a click, and returns whether it changed the selection by it. */
  click: (click: Click) => boolean;
  /** enter goes inside the group that holds the key, with only that member selected. */
  enter: (key: string) => void;
  /** leave selects the whole group a person is inside, or clears the selection. */
  leave: () => void;
  /** all selects every item that no lock holds. */
  all: () => void;
  /** kind adds each item of a kind in the selection. */
  kind: () => void;
  /** unitOf returns what a right-click on the key acts on: what its lock holds, or what
   * a press on it takes. */
  unitOf: (key: string) => string[];
}

interface Doc extends Pick<schematic.Schematic, "nodes" | "edges"> {
  parentOf: Map<string, string>;
}

export interface UseSelectionParams {
  selected?: string[];
  onChange?: (selected: string[]) => void;
}

const NONE: string[] = [];

/** useSelection gives the canvas the selection that its caller holds. */
export const useSelection = ({
  selected = NONE,
  onChange,
}: UseSelectionParams): Selection => {
  const read = useRead();
  const readConfig = useReadConfig();
  const edges = useAllEdges();
  const parentOf = useParentOf();
  const keys = useExistingKeys({ keys: selected });
  const ref = useSyncedRef(keys);
  const [entered, setEntered] = useState<string | null>(null);
  const focus = Group.focusOf(entered, keys, parentOf);
  const focusRef = useSyncedRef(focus);
  const several = Group.unitsOf(keys, parentOf, edges).length > 1;

  const readDoc = (): Doc => {
    const { nodes, edges } = read() ?? { nodes: [], edges: [] };
    return { nodes, edges, parentOf: Group.buildParentOf(nodes) };
  };

  const select = (keys: string[], nextFocus?: string | null): string[] => {
    const { edges, parentOf } = readDoc();
    const next = Group.withLines(keys, parentOf, edges);
    const f = nextFocus === undefined ? focusRef.current : nextFocus;
    setEntered(Group.focusOf(f, next, parentOf));
    onChange?.(next);
    return next;
  };

  // A press on a member takes its whole group, or inside a group the item of the group
  // that holds it. A junction is a grip of its lines, so a press takes it alone.
  const closureOf = (keys: string[], { parentOf }: Doc): string[] => {
    const isJunction = (key: string): boolean => {
      const config = readConfig(key);
      return config != null && Node.isConfig(config) && Node.isJunction(config);
    };
    return unique.unique([
      ...Group.closure(
        keys.filter((k) => !isJunction(k)),
        parentOf,
        focusRef.current,
      ),
      ...keys.filter(isJunction),
    ]);
  };

  const press = (keys: string[]): void => void select(closureOf(keys, readDoc()));

  const unitOf = (key: string): string[] => {
    const doc = readDoc();
    const { nodes, edges, parentOf } = doc;
    // A locked item is what its lock holds, even inside a group that is not locked.
    const unit = Group.pinnedOf(nodes, edges).has(key)
      ? Group.withMembers(
          [Group.lockHolderOf(key, parentOf, Group.lockedOf(nodes))],
          parentOf,
        )
      : closureOf([key], doc);
    return Group.withLines(unit, parentOf, edges);
  };

  const drill = (key: string): boolean => {
    const { nodes, parentOf } = readDoc();
    const drilled = Group.drillIn(key, parentOf, Group.lockedOf(nodes));
    if (drilled == null) return false;
    select(drilled, parentOf.get(key) ?? null);
    return true;
  };

  // In a selection of several items, a click on one keeps only it (its whole group for
  // a member), and a Shift-click takes it out or adds it. A click on empty space inside
  // the selection box clears the selection, as anywhere on the canvas.
  const click = ({ item, shift, inBox, before }: Click): boolean => {
    const { edges, parentOf } = readDoc();
    const current = ref.current;
    const several = Group.unitsOf(current, parentOf, edges).length > 1;
    if (!shift && !several && item != null && before.includes(item)) {
      const parent = parentOf.get(item);
      if (
        parent != null &&
        before.includes(parent) &&
        Node.GroupBox.isAssembly(readConfig(parent)) &&
        drill(item)
      )
        return true;
    }
    if (!inBox && (!several || item == null || !current.includes(item))) return false;
    if (item == null) {
      if (!shift) select([]);
      return true;
    }
    const unit = unitOf(item);
    if (!shift) select(unit);
    else if (unit.every((k) => current.includes(k)))
      select(current.filter((k) => !unit.includes(k)));
    else select([...current, ...unit]);
    return true;
  };

  const leave = (): void => {
    const f = focusRef.current;
    const { parentOf } = readDoc();
    if (f == null) select([]);
    else select(Group.withMembers([f], parentOf), parentOf.get(f) ?? null);
  };

  const all = (): void => {
    const { nodes, edges } = readDoc();
    const pinned = Group.pinnedOf(nodes, edges);
    select([...nodes, ...edges].map(({ key }) => key).filter((k) => !pinned.has(k)));
  };

  const kind = (): void => {
    const { nodes, edges } = readDoc();
    const pinned = Group.pinnedOf(nodes, edges);
    select(sameKind({ nodes, edges, selected: ref.current, pinned }));
  };

  return {
    keys,
    ref,
    focus,
    several,
    select,
    press,
    click,
    enter: (key) => void drill(key),
    leave,
    all,
    kind,
    unitOf,
  };
};
