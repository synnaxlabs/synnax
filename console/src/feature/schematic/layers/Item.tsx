// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { context } from "@synnaxlabs/lyra/context";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Text } from "@synnaxlabs/lyra/text";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Schematic } from "@synnaxlabs/pluto";
import {
  type DragEvent,
  type MouseEvent,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { Glyph } from "@/feature/schematic/layers/Glyph";
import { CSS } from "@/platform/css";

type Zone = Schematic.Layers.Zone;

/** HAUL_TYPE is the type of a symbol or group that drags in the layers. */
export const HAUL_TYPE = "schematic_layer";

const canDropLayer = Haul.canDropOfType(HAUL_TYPE);

/** ITEM_CLASS marks an item of the layers. */
export const ITEM_CLASS = CSS.BE("schematic-layers", "item");

const DROP_CLASSES: Record<Zone, string> = {
  before: CSS.BEM("schematic-layers", "item", "drop-before"),
  after: CSS.BEM("schematic-layers", "item", "drop-after"),
  inside: CSS.BEM("schematic-layers", "item", "drop-inside"),
};

const GROUP_NAME = Schematic.Node.resolveSpec(Schematic.Node.GroupBox.VARIANT).name;

/** Actions are what an item of the layers asks of the panel. */
export interface Actions {
  drag: (key: string, event: DragEvent) => void;
  dragEnd: (event: DragEvent) => void;
  /** @returns the dragged items that the drop moves. */
  drop: (target: string, zone: Zone, items: Haul.Item[]) => Haul.Item[];
  /** renamable is whether the menu offers to rename the item. */
  menu: (key: string, event: MouseEvent, renamable: boolean) => void;
  open: () => void;
}

const [ActionsContext, useActionsContext] = context.create<Actions>({
  displayName: "Layers.ActionsContext",
  providerName: "Layers.Body",
});

export { ActionsContext };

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

interface ThumbProps {
  config: Schematic.Node.Config;
}

const Thumb = ({ config }: ThumbProps): ReactElement => {
  const { Preview } = Schematic.Node.resolveSpec(config.variant);
  return (
    <div className={CSS.BE("schematic-layers", "thumb")}>
      <Preview {...config} scale={0.5} />
    </div>
  );
};

const renameOf = (
  key: string,
  config: Schematic.ElementConfig | undefined,
  dispatch: (actions: schematic.Action[]) => void,
): ((name: string) => void) | undefined => {
  if (config == null) return undefined;
  if (config.variant === Schematic.Node.GroupBox.VARIANT)
    return (name) =>
      dispatch(
        schematic.setChanged({
          key,
          base: config,
          next: { ...config, name: name === GROUP_NAME ? "" : name },
        }),
      );
  if (!Schematic.Node.isConfig(config) || !("label" in config)) return undefined;
  return (name) =>
    dispatch(
      schematic.setChanged({
        key,
        base: config,
        next: { ...config, label: { ...config.label, label: name } },
      }),
    );
};

/** Item is one symbol, group, line, or Lines item of the layers. */
export const Item = (props: Tree.ItemRenderProps<string>): ReactElement | null => {
  const { itemKey } = props;
  const item = List.useItem<string, Schematic.Layers.Item>(itemKey);
  const config = Schematic.useElementConfig({ elKey: itemKey });
  const actions = useActionsContext("Layers.Item");
  const dispatch = Schematic.useSingleDispatch();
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
  // An item that a drop or a removal takes away under the pointer gets no mouse leave.
  const hovered = useRef(false);
  useEffect(
    () => () => {
      if (hovered.current) highlight([]);
    },
    [highlight],
  );
  if (item == null) return null;
  const { kind, name, locked } = item;
  const movable = kind === "symbol" || kind === "group";
  const rename = movable ? renameOf(itemKey, config, dispatch) : undefined;
  const handleMouseEnter = () => {
    hovered.current = true;
    highlight(kind === "lines" ? (item.lines ?? []) : [itemKey]);
  };
  const handleMouseLeave = () => {
    hovered.current = false;
    highlight([]);
  };
  const handleLock = (e: MouseEvent) => {
    e.stopPropagation();
    dispatch(schematic.set({ path: ["nodes", itemKey, "locked"], value: !locked }));
  };
  return (
    <Tree.Item
      {...props}
      {...dragOverProps}
      {...dropProps}
      className={CSS.cls(
        ITEM_CLASS,
        locked && CSS.BEM("schematic-layers", "item", "locked"),
        over && dragging && droppable && zone != null && DROP_CLASSES[zone],
      )}
      draggable={movable}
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
        <Thumb config={config} />
      )}
      {kind === "group" && <Icon.Group />}
      {(kind === "lines" || kind === "line") && <Glyph variant={item.variant} />}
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
