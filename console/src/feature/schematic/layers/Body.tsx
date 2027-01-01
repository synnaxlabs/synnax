// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Component } from "@synnaxlabs/lyra/component";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Diagram, Schematic } from "@synnaxlabs/pluto";
import { deep, state, unique } from "@synnaxlabs/x";
import {
  type DragEvent,
  type MouseEvent,
  type ReactElement,
  type ReactNode,
  useLayoutEffect,
  useState,
} from "react";

import {
  type Actions,
  ActionsContext,
  HAUL_TYPE,
  Item,
  ITEM_CLASS,
  Within,
} from "@/feature/schematic/layers/Item";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";
import { Session } from "@/session";

type Branch = Schematic.Layers.Branch;

const item = Component.renderProp(Item);

const idOf = (keys: readonly string[]): string => [...keys].sort().join(" ");

interface Index {
  /** parent is the item that lists each item. */
  parent: Map<string, string>;
  branch: Map<string, Branch>;
}

const indexOf = (tree: Branch[]): Index => {
  const parent = new Map<string, string>();
  const branch = new Map<string, Branch>();
  const visit = (level: Branch[], holder?: string): void => {
    for (const b of level) {
      branch.set(b.key, b);
      if (holder != null) parent.set(b.key, holder);
      if (b.children != null) visit(b.children, b.key);
    }
  };
  visit(tree);
  return { parent, branch };
};

const below = (b: Branch | undefined): string[] =>
  (b?.children ?? []).flatMap((c) => [c.key, ...below(c)]);

// matching keeps the items that match and the items that hold a match, and adds the
// keys of the holders to holders.
const matching = (
  level: Branch[],
  matches: (key: string) => boolean,
  holders: string[],
): Branch[] =>
  level.flatMap((b) => {
    const children = b.children == null ? [] : matching(b.children, matches, holders);
    if (children.length > 0) {
      holders.push(b.key);
      return [{ key: b.key, children }];
    }
    return matches(b.key) ? [{ key: b.key }] : [];
  });

export interface BodyProps {
  /** term filters the layers by name. */
  term: string;
}

/**
 * Body is the tree of the layers. An item stands for what it holds: a group for its
 * members and lines, a Lines item for its lines. Empty space acts as the empty canvas.
 */
export const Body = ({ term }: BodyProps): ReactElement => {
  const key = Schematic.useKey();
  const dispatch = Session.useDispatch();
  const { tree, items } = Schematic.useLayers();
  const parentOf = Schematic.useParentOf();
  const selected = Session.Schematic.useSelectSelected();
  const select = Schematic.useSelect();
  const openMenu = Schematic.Menu.useOpen();
  const move = Schematic.useMoveLayers();
  const { startDrag, onDragEnd } = Haul.useDrag({ type: HAUL_TYPE });
  // Shift, and Cmd or Ctrl, add to the selection of the tree or take from it.
  const modifiers = Cursor.useModifiersRef();
  const store = List.useMapData<string, Schematic.Layers.Item>({ initialData: items });
  useLayoutEffect(() => {
    const changed = items.filter((i) => !deep.equal(store.getItem(i.key), i));
    if (changed.length > 0) store.setItem(changed);
  }, [items, store]);
  const [expanded, setExpanded] = useState<string[]>([]);
  // own is the last selection the panel made, and seen the last one it looked at.
  const [own, setOwn] = useState("");
  const [seen, setSeen] = useState("");

  const byKey = new Map(items.map((i) => [i.key, i]));
  const { parent, branch } = indexOf(tree);
  const selectedSet = new Set(selected);
  const treeSelected = selected.filter((k) => byKey.has(k));
  for (const i of items)
    if (
      i.lines != null &&
      i.lines.length > 0 &&
      i.lines.every((l) => selectedSet.has(l))
    )
      treeSelected.push(i.key);

  // The items that a selected item holds come along with it, so they show fainter.
  const treeSelectedSet = new Set(treeSelected);
  const isWithin = (k: string): boolean => {
    const holder = parent.get(k);
    return holder != null && (treeSelectedSet.has(holder) || isWithin(holder));
  };
  const within = treeSelected.filter(isWithin);

  // Only a selection made on the canvas opens the items that hold it, so an item picked
  // here stays as the person left it. An item whose holder is selected shows in it.
  const selection = idOf(selected);
  if (seen !== selection) {
    setSeen(selection);
    if (selection !== own) {
      const reveal = new Set<string>();
      for (const k of selected) {
        const chain: string[] = [];
        for (let p = parent.get(k); p != null; p = parent.get(p)) chain.push(p);
        if (!chain.some((p) => selectedSet.has(p)))
          for (const p of chain) reveal.add(p);
      }
      const closed = [...reveal].filter((k) => !expanded.includes(k));
      if (closed.length > 0) setExpanded([...expanded, ...closed]);
    }
  }

  const search = term.trim().toLowerCase();
  let shape = Tree.flatten({ nodes: tree, expanded });
  if (search !== "") {
    const holders: string[] = [];
    const filtered = matching(
      tree,
      (k) => byKey.get(k)?.name.toLowerCase().includes(search) ?? false,
      holders,
    );
    shape = Tree.flatten({ nodes: filtered, expanded: [...holders, ...expanded] });
  }

  const heldBy = (k: string): string[] => {
    const held = byKey.get(k);
    if (held?.kind === "lines") return held.lines ?? [];
    if (held?.kind !== "group") return [k];
    const lines = below(branch.get(k)).filter((c) => byKey.get(c)?.kind === "line");
    return [...Schematic.Group.withMembers([k], parentOf), ...lines];
  };

  const pick = (keys: string[]): string[] => {
    const next = select(unique.unique(keys));
    setOwn(idOf(next));
    return next;
  };

  // A plain click selects what the item holds. A modifier click keeps the selection
  // that the tree does not show, such as the lines of a closed Lines item, and drops
  // all that an item taken out holds, even when a selected holder still holds it.
  const handleSelectedChange = (next: string[]) => {
    if (!Select.hasModifier(modifiers.current)) {
      pick(next.flatMap(heldBy));
      return;
    }
    const nextSet = new Set(next);
    const shown = new Set(shape.keys);
    const dropped = new Set(
      treeSelected.filter((k) => !nextSet.has(k)).flatMap(heldBy),
    );
    const kept = selected.filter((k) => !shown.has(k));
    pick([...kept, ...next.flatMap(heldBy)].filter((k) => !dropped.has(k)));
  };

  const treeProps = Tree.use({
    nodes: tree,
    selected: treeSelected,
    onSelectedChange: (next) => handleSelectedChange(state.resolve(next, treeSelected)),
    expanded,
    onExpandedChange: (next) => setExpanded(state.resolve(next, expanded)),
    toggleOn: "caret",
  });
  // A click on a group or Lines item also opens or closes it. The caret only toggles.
  const handleSelect: Tree.UseReturn<string>["onSelect"] = (keys, extra) => {
    treeProps.onSelect(keys, extra);
    const { clicked } = extra;
    if (clicked == null || Select.hasModifier(modifiers.current)) return;
    if (branch.get(clicked)?.children != null) treeProps.toggle(clicked);
  };

  const folders = [...branch.values()]
    .filter((b) => b.children != null && b.children.length > 0)
    .map((b) => b.key);
  const expandable = folders.some((k) => !expanded.includes(k));
  const collapsible = folders.some((k) => expanded.includes(k));
  const expandAll = (
    <Menu.Item itemKey="expand-all" onClick={() => setExpanded(folders)}>
      <Icon.Caret.Down />
      Expand all
    </Menu.Item>
  );
  const collapseAll = (
    <Menu.Item itemKey="collapse-all" onClick={() => setExpanded([])}>
      <Icon.Caret.Right />
      Collapse all
    </Menu.Item>
  );

  const handleDrag = (k: string, event: DragEvent) => {
    // A lock holds its items in place, so a drag leaves them out.
    const movable = (c: string): boolean => {
      const item = byKey.get(c);
      return (item?.kind === "symbol" || item?.kind === "group") && !item.pinned;
    };
    const keys = treeSelected.includes(k) ? treeSelected.filter(movable) : [k];
    const dragged = byKey.get(k);
    startDrag({
      event,
      items: keys.map((c) => ({ type: HAUL_TYPE, key: c })),
      preview: (
        <Haul.Preview
          icon={dragged?.kind === "group" ? <Icon.Group /> : undefined}
          name={dragged?.name ?? ""}
          count={keys.length}
        />
      ),
    });
  };

  const handleDrop = (
    target: string,
    zone: Schematic.Layers.Zone,
    hauled: Haul.Item[],
  ): Haul.Item[] => {
    const moving = hauled.map((h) => String(h.key));
    if (!move({ moving, target, zone })) return [];
    pick(moving.flatMap(heldBy));
    return hauled;
  };

  // The canvas owns the menu. A right-click selects the item unless the selection
  // already holds all of it, and the menu acts on the selection.
  const handleMenu = (k: string, e: MouseEvent, renameable: boolean) => {
    const held = heldBy(k);
    const keys = held.every((h) => selectedSet.has(h)) ? selected : pick(held);
    const folder = branch.get(k)?.children != null;
    openMenu({
      keys,
      at: { x: e.clientX, y: e.clientY },
      items: (
        <>
          {renameable && (
            <ContextMenu.RenameItem onClick={() => Text.edit(List.itemNameID(k))} />
          )}
          <Diagram.Menu.ZoomItem command="selection" />
          {folder && collapsible && collapseAll}
        </>
      ),
    });
  };

  const handleOpen = () => {
    dispatch(Session.Schematic.selectToolbarTab({ key, tab: "properties" }));
    dispatch(Session.Nav.showBottom({}));
  };

  const actionsRef = useSyncedRef({
    drag: handleDrag,
    dragEnd: onDragEnd,
    drop: handleDrop,
    menu: handleMenu,
    open: handleOpen,
  });
  const actions: Actions = {
    drag: (k, e) => actionsRef.current.drag(k, e),
    dragEnd: (e) => actionsRef.current.dragEnd(e),
    drop: (target, zone, hauled) => actionsRef.current.drop(target, zone, hauled),
    menu: (k, e, renameable) => actionsRef.current.menu(k, e, renameable),
    open: () => actionsRef.current.open(),
  };

  const isEmpty = (e: MouseEvent): boolean =>
    !(e.target instanceof Element) || e.target.closest(`.${ITEM_CLASS}`) == null;
  const handleClick = (e: MouseEvent) => {
    if (isEmpty(e) && selected.length > 0) pick([]);
  };
  const handleContextMenu = (e: MouseEvent) => {
    if (!isEmpty(e)) return;
    if (selected.length > 0) pick([]);
    let panelItems: ReactNode = null;
    if (expandable || collapsible)
      panelItems = (
        <>
          {expandable && expandAll}
          {collapsible && collapseAll}
        </>
      );
    openMenu({ keys: [], at: { x: e.clientX, y: e.clientY }, items: panelItems });
  };

  return (
    <Flex.Box
      y
      grow
      empty
      className={CSS.BE("schematic-layers", "body")}
      onClick={handleClick}
      onContextMenu={handleContextMenu}
    >
      <Within.Context value={within}>
        <ActionsContext value={actions}>
          <Tree.Tree<string, Schematic.Layers.Item>
            {...treeProps}
            onSelect={handleSelect}
            shape={shape}
            getItem={store.getItem}
            subscribe={store.subscribe}
          >
            {item}
          </Tree.Tree>
        </ActionsContext>
      </Within.Context>
    </Flex.Box>
  );
};
