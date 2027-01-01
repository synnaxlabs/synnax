// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Button } from "@synnaxlabs/lyra/button";
import { context } from "@synnaxlabs/lyra/context";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Schematic } from "@synnaxlabs/pluto";
import { type DragEvent, type MouseEvent, type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";

type Zone = Schematic.Layers.Zone;

/** HAUL_TYPE is the type of a symbol or group that drags in the layers. */
export const HAUL_TYPE = "schematic_layer";

const canDropLayer = Haul.canDropOfType(HAUL_TYPE);

/** ITEM_CLASS marks an item of the layers. */
export const ITEM_CLASS = CSS.BE("schematic-layers", "item");

const DROP_CLASSES: Record<Exclude<Zone, "inside">, string> = {
  before: CSS.BEM("schematic-layers", "item", "drop-before"),
  after: CSS.BEM("schematic-layers", "item", "drop-after"),
};

/** Actions are what an item of the layers asks of the panel. */
export interface Actions {
  drag: (key: string, event: DragEvent) => void;
  dragEnd: (event: DragEvent) => void;
  /** @returns the dragged items that the drop moves. */
  drop: (target: string, zone: Zone, items: Haul.Item[]) => Haul.Item[];
  /** renameable is whether the menu offers to rename the item. */
  menu: (key: string, event: MouseEvent, renameable: boolean) => void;
  open: () => void;
}

const [ActionsContext, useActionsContext] = context.create<Actions>({
  displayName: "Layers.ActionsContext",
  providerName: "Layers.Body",
});

/** HeldContext holds the items that a selected group holds. */
const [HeldContext, useHeld] = context.create<ReadonlySet<string>>({
  defaultValue: new Set(),
  displayName: "Layers.HeldContext",
});

export { ActionsContext, HeldContext };

// A drop over a group's middle half goes inside it. Any other drop goes over or under.
const zoneOf = (event: DragEvent, kind: Schematic.Layers.Kind): Zone => {
  const { top, height } = event.currentTarget.getBoundingClientRect();
  const at = (event.clientY - top) / height;
  if (kind !== "group") return at < 0.5 ? "before" : "after";
  if (at < 0.25) return "before";
  return at > 0.75 ? "after" : "inside";
};

// A line and the Lines item of a group sit where their group puts them, so they take no
// drop. The top-level Lines item stands for the place of the lines in the stack.
const takesDrop = (item: Schematic.Layers.Item): boolean =>
  item.kind === "symbol" ||
  item.kind === "group" ||
  item.key === Schematic.Layers.LINES;

/** Item is one symbol, group, line, or Lines item of the layers. */
export const Item = (props: Tree.ItemRenderProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<string, Schematic.Layers.Item>(itemKey);
  const config = Schematic.useElementConfig({ elKey: itemKey });
  const actions = useActionsContext("Layers.Item");
  const held = useHeld().has(itemKey);
  const dispatch = Schematic.useSingleDispatch();
  const lock = Schematic.useLock();
  const highlight = Schematic.useHighlight();
  const [zone, setZone] = useState<Zone | null>(null);
  const { over, ...dragOverProps } = Haul.useDragOver();
  const dragging = canDropLayer(Haul.useDraggingState());
  const droppable = item != null && takesDrop(item);
  const dropProps = Haul.useDrop({
    type: HAUL_TYPE,
    canDrop: (state) => droppable && canDropLayer(state),
    onDragOver: ({ event }) => {
      if (event != null && item != null) setZone(zoneOf(event, item.kind));
    },
    onDrop: ({ items, event }) =>
      event == null || item == null
        ? []
        : actions.drop(itemKey, zoneOf(event, item.kind), items),
  });
  if (item == null) return null;
  const { kind, name, locked, pinned } = item;
  const movable = kind === "symbol" || kind === "group";
  const rename =
    kind === "lines"
      ? undefined
      : (n: string) =>
          dispatch(
            Schematic.renameElement(kind === "line" ? "edges" : "nodes", itemKey, n),
          );
  const handleMouseEnter = () =>
    highlight(kind === "lines" ? (item.lines ?? []) : [itemKey]);
  const handleMouseLeave = () => highlight([]);
  const handleLock = (e: MouseEvent) => {
    e.stopPropagation();
    lock.set([itemKey], !locked);
  };
  const dropZone = over && dragging && droppable ? zone : null;
  return (
    <Tree.Item
      {...props}
      {...dragOverProps}
      {...dropProps}
      className={CSS.cls(
        ITEM_CLASS,
        locked && CSS.BEM("schematic-layers", "item", "locked"),
        held && CSS.BEM("schematic-layers", "item", "held"),
        dropZone != null && dropZone !== "inside" && DROP_CLASSES[dropZone],
      )}
      draggingOver={dropZone === "inside"}
      draggable={movable && !pinned}
      onDragStart={(e: DragEvent) => actions.drag(itemKey, e)}
      onDragEnd={actions.dragEnd}
      onMouseEnter={handleMouseEnter}
      onMouseLeave={handleMouseLeave}
      onContextMenu={(e: MouseEvent) => actions.menu(itemKey, e, rename != null)}
      onDoubleClick={actions.open}
    >
      {(kind === "symbol" || kind === "line") && (
        <span className={CSS.BE("schematic-layers", "caret-space")} />
      )}
      {kind === "symbol" && config != null && Schematic.Node.isConfig(config) && (
        <Schematic.Node.Thumbnail config={config} />
      )}
      {kind === "group" && <Icon.Group />}
      {(kind === "lines" || kind === "line") && (
        <Schematic.Edge.Preview
          variant={item.variant}
          className={CSS.BE("schematic-layers", "glyph")}
        />
      )}
      <Text.MaybeEditable
        id={List.itemNameID(itemKey)}
        allowDoubleClick={false}
        value={name}
        onChange={rename}
        overflow="fade"
        className={CSS.BE("schematic-layers", "name")}
      />
      {kind === "lines" && (
        <Text.Text
          level="small"
          color={8}
          className={CSS.BE("schematic-layers", "count")}
        >
          {item.lines?.length ?? 0}
        </Text.Text>
      )}
      {movable && (
        <Button.Button
          size="tiny"
          variant="text"
          reveal={!locked}
          tooltip={locked ? "Unlock" : "Lock"}
          aria-label={`${locked ? "Unlock" : "Lock"} ${name}`}
          onClick={handleLock}
        >
          {locked ? <Icon.Lock /> : <Icon.Unlock />}
        </Button.Button>
      )}
    </Tree.Item>
  );
};
