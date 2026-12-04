// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import type { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Form } from "@synnaxlabs/lyra/form";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Tree } from "@synnaxlabs/lyra/tree";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { Schematic } from "@synnaxlabs/pluto";
import { type record, state } from "@synnaxlabs/x";
import pluralize from "pluralize";
import {
  type DragEvent,
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { Group } from "@/feature/schematic/symbol/edit/Group";
import { type Actions, MenuItems } from "@/feature/schematic/symbol/edit/Selection";
import { Spec } from "@/feature/schematic/symbol/spec";
import { Clipboard } from "@/platform/clipboard";
import { ContextMenu } from "@/platform/context-menu";
import { CSS } from "@/platform/css";

const path = Schematic.Symbol.formPath;

const WHOLE_DRAWING = "whole-drawing";

// Shift, and Cmd or Ctrl, add to the selection of the tree or take from it.
const ADDITIVE_TRIGGERS: Triggers.Trigger[] = [["Shift"], ["Control"]];

// Tree keys are DOM ids. A selector can hold spaces, so the key encodes it.
const shapeKey = (part: string, entry: Spec.Shape): string =>
  `${part}:${encodeURIComponent(entry.selector)}`;

interface PartShape {
  part: schematic.symbol.Part;
  entry: Spec.Shape;
}

export interface PartListProps {
  /**
   * members are the selected parts and shapes, or null when a handle, state, or command
   * is selected.
   */
  members: Spec.Members | null;
  onSelect: (members: Spec.Members) => void;
  actions: Actions;
  /** onHover receives the part under the pointer, or undefined when it leaves. */
  onHover: (part?: string) => void;
  /** onShapeHover receives the selector of the shape item under the pointer. */
  onShapeHover: (selector?: string) => void;
  /** canvasHover is the selector of the shape under the pointer on the canvas. */
  canvasHover?: string;
}

interface MarkProps extends PropsWithChildren {
  tip: string;
}

// Mark shows that a part has a feature, and names it on hover.
const Mark = ({ tip, children }: MarkProps): ReactElement => (
  <Tooltip.Dialog>
    <Text.Text level="small">{tip}</Text.Text>
    <Text.Text level="small" color={8}>
      {children}
    </Text.Text>
  </Tooltip.Dialog>
);

const KIND_ICONS: Record<Spec.Kind, Icon.ReactElement> = {
  path: <Icon.Shape.Path />,
  rect: <Icon.Shape.Rectangle />,
  circle: <Icon.Shape.Circle />,
  ellipse: <Icon.Shape.Circle />,
  polygon: <Icon.Shape.Polygon />,
  polyline: <Icon.Shape.Polyline />,
  line: <Icon.Shape.Line />,
  text: <Icon.Shape.Text />,
  use: <Icon.Shape.Copy />,
  image: <Icon.Shape.Image />,
  g: <Icon.Shape.Group />,
};

const kindIcon = (kind: string): Icon.ReactElement =>
  Spec.isKind(kind) ? KIND_ICONS[kind] : <Icon.Shape.Path />;

// HAUL_TYPE is the type of a part or shape that drags onto a part.
const HAUL_TYPE = "symbol_shape";

const canDropShape = Haul.canDropOfType(HAUL_TYPE);

// Move moves the dragged parts and shapes into a part, and returns the ones it moves.
type Move = (part: string, items: Haul.Item[]) => Haul.Item[];

// useShapeDrop makes an element take the parts and shapes dropped on it.
const useShapeDrop = (onDrop: (items: Haul.Item[]) => Haul.Item[]) => {
  const { over, ...dragOverProps } = Haul.useDragOver();
  const droppable = canDropShape(Haul.useDraggingState());
  const dropProps = Haul.useDrop({
    type: HAUL_TYPE,
    canDrop: canDropShape,
    onDrop: ({ items }) => onDrop(items),
  });
  return { draggingOver: droppable && over, ...dragOverProps, ...dropProps };
};

interface ItemProps extends Tree.ItemRenderProps<string> {
  onHover: (part?: string) => void;
}

const WholeItem = ({ onHover, ...rest }: ItemProps): ReactElement => (
  <Tree.Item {...rest} level="small" onMouseEnter={() => onHover(undefined)}>
    <Icon.Schematic />
    <Text.Text level="small">Whole drawing</Text.Text>
  </Tree.Item>
);

interface PartItemProps extends ItemProps {
  lit: boolean;
  onMove: Move;
  onRemove: (part: string) => void;
  onDragStart: (key: string, event: DragEvent) => void;
  onDragEnd: (event: DragEvent) => void;
}

const PartItem = ({
  lit,
  onHover,
  onMove,
  onRemove,
  onDragStart,
  onDragEnd,
  ...rest
}: PartItemProps) => {
  const { itemKey } = rest;
  const dropProps = useShapeDrop((items) => onMove(itemKey, items));
  const looks = Form.useFieldValue(path.data.looks);
  const interactions = Form.useFieldValue(path.data.interactions);
  const name = Form.useField(path.data.parts[itemKey].name, { optional: true });
  if (name == null) return null;
  const mine = looks.filter((l) => l.part === itemKey);
  const byState = mine.some((l) => l.when != null);
  const moves = mine.some((l) => l.motion != null || l.blink != null);
  const clicks = interactions.some((i) => i.part === itemKey);
  return (
    <Tree.Item
      {...rest}
      {...dropProps}
      draggable
      onDragStart={(e) => onDragStart(itemKey, e)}
      onDragEnd={onDragEnd}
      level="small"
      hovered={lit}
      onMouseEnter={() => onHover(itemKey)}
      onMouseLeave={() => onHover(undefined)}
    >
      <Text.MaybeEditable
        id={List.itemNameID(itemKey)}
        level="small"
        overflow="fade"
        grow
        value={name.value}
        onChange={name.onChange}
      />
      {byState && (
        <Mark tip="Changes by state">
          <Icon.Enumeration />
        </Mark>
      )}
      {moves && (
        <Mark tip="Moves or blinks">
          <Icon.Rotate />
        </Mark>
      )}
      {clicks && (
        <Mark tip="Sends a command on click">
          <Icon.Click />
        </Mark>
      )}
      <Button.Button
        onClick={(e) => {
          e.stopPropagation();
          onRemove(itemKey);
        }}
        size="small"
        variant="text"
        tooltip="Remove part"
        aria-label={`Remove ${name.value}`}
        reveal
      >
        <Icon.Close />
      </Button.Button>
    </Tree.Item>
  );
};

interface ShapeItemProps extends Tree.ItemRenderProps<string> {
  shape: PartShape;
  lit: boolean;
  onHover: (selector?: string) => void;
  onRename: (shape: PartShape, name: string) => void;
  onRemove: (shape: PartShape) => void;
  onDragStart: (key: string, event: DragEvent) => void;
  onDragEnd: (event: DragEvent) => void;
  onMove: Move;
}

const ShapeItem = ({
  shape,
  lit,
  onHover,
  onRename,
  onRemove,
  onDragStart,
  onDragEnd,
  onMove,
  ...rest
}: ShapeItemProps) => {
  const { part, entry } = shape;
  // A drop on a shape moves the dropped shapes into its part.
  const dropProps = useShapeDrop((items) => onMove(part.key, items));
  // An item that a move or a removal takes away under the pointer gets no mouse leave.
  const hovered = useRef(false);
  useEffect(
    () => () => {
      if (hovered.current) onHover(undefined);
    },
    [onHover],
  );
  return (
    <Tree.Item
      {...rest}
      {...dropProps}
      draggable
      onDragStart={(e) => onDragStart(rest.itemKey, e)}
      onDragEnd={onDragEnd}
      level="small"
      hovered={lit}
      onMouseEnter={() => {
        hovered.current = true;
        onHover(entry.selector);
      }}
      onMouseLeave={() => {
        hovered.current = false;
        onHover(undefined);
      }}
    >
      {kindIcon(entry.kind)}
      <Text.MaybeEditable
        id={List.itemNameID(rest.itemKey)}
        level="small"
        overflow="fade"
        grow
        value={entry.name}
        onChange={(name) => onRename(shape, name)}
      />
      {entry.count > 1 && (
        <Text.Text level="small" color={8}>
          {pluralize("shape", entry.count, true)}
        </Text.Text>
      )}
      <Button.Button
        onClick={(e) => {
          e.stopPropagation();
          onRemove(shape);
        }}
        size="small"
        variant="text"
        tooltip={`Remove from ${part.name}`}
        aria-label={`Remove ${entry.name} from ${part.name}`}
        reveal
      >
        <Icon.Close />
      </Button.Button>
    </Tree.Item>
  );
};

/**
 * PartList is the tree of the whole drawing and the parts of the symbol, with the
 * shapes of each part under it. It selects any number of parts and shapes, which drag
 * together onto a part.
 */
export const PartList = ({
  members,
  onSelect,
  actions,
  onHover,
  onShapeHover,
  canvasHover,
}: PartListProps): ReactElement => {
  const parts = Form.useFieldValue(path.data.parts);
  const markup = Form.useFieldValue(path.data.drawing.markup);
  const { set } = Form.useContext();
  const { startDrag, onDragEnd } = Haul.useDrag({ type: HAUL_TYPE });
  const menuProps = Menu.useContextMenu();
  const copy = Clipboard.useCopy();
  const [expanded, setExpanded] = useState<string[]>([]);
  // A shape selected from outside the tree, such as from the canvas, opens its part.
  const holders = parts
    .filter((p) => p.selectors.some((s) => members?.shapes.includes(s) === true))
    .map((p) => p.key);
  const [revealed, setRevealed] = useState(holders.join(" "));
  if (revealed !== holders.join(" ")) {
    setRevealed(holders.join(" "));
    const closed = holders.filter((k) => !expanded.includes(k));
    if (closed.length > 0) setExpanded([...expanded, ...closed]);
  }

  const root = Schematic.Node.Region.parseSVG(markup);
  const shapes = new Map<string, PartShape>();
  const nodes: Tree.Node[] = [
    { key: WHOLE_DRAWING },
    ...parts.map((part) => {
      // A part always shows its caret, as an empty folder does. A closed part lists no
      // entries, so a large drawing reads only what is open.
      if (root == null || !expanded.includes(part.key))
        return { key: part.key, children: [] };
      const children = Spec.shapesOf(root, part.selectors).map((entry) => {
        const key = shapeKey(part.key, entry);
        shapes.set(key, { part, entry });
        return { key };
      });
      return { key: part.key, children };
    }),
  ];
  const isPart = (key: string) => parts.some((p) => p.key === key);
  const membersOf = (keys: string[]): Spec.Members => ({
    parts: keys.filter(isPart),
    shapes: keys.flatMap((k) => {
      const shape = shapes.get(k);
      return shape == null ? [] : [shape.entry.selector];
    }),
  });
  const selected =
    members == null
      ? []
      : members.parts.length + members.shapes.length === 0
        ? [WHOLE_DRAWING]
        : [
            ...members.parts,
            ...[...shapes.entries()]
              .filter(([, s]) => members.shapes.includes(s.entry.selector))
              .map(([k]) => k),
          ];

  const additive = Triggers.useHeldRef({ triggers: ADDITIVE_TRIGGERS, loose: true });
  const tree = Tree.use({
    nodes,
    expanded,
    onExpandedChange: setExpanded,
    selected,
    onSelectedChange: (next) => {
      const keys = state.resolve(next, selected);
      // The whole drawing is no part, so picking it clears the others.
      if (keys.includes(WHOLE_DRAWING) && !selected.includes(WHOLE_DRAWING))
        return onSelect({ parts: [], shapes: [] });
      const picked = membersOf(keys.filter((k) => k !== WHOLE_DRAWING));
      if (!additive.current.held) return onSelect(picked);
      // An added item keeps the selected shapes that the tree does not list, such as a
      // shape of no part or of a closed part.
      const listed = new Set([...shapes.values()].map((s) => s.entry.selector));
      const unlisted = members?.shapes.filter((s) => !listed.has(s)) ?? [];
      onSelect({ ...picked, shapes: [...picked.shapes, ...unlisted] });
    },
  });

  // A drag from a selected item carries the whole selection.
  const dragItems = (key: string, event: DragEvent) => {
    const keys = selected.includes(key)
      ? selected.filter((k) => k !== WHOLE_DRAWING)
      : [key];
    const shape = shapes.get(key);
    startDrag({
      event,
      items: keys.map((k) => ({ type: HAUL_TYPE, key: k })),
      preview: (
        <Haul.Preview
          icon={shape == null ? <Icon.Group /> : kindIcon(shape.entry.kind)}
          name={shape?.entry.name ?? parts.find((p) => p.key === key)?.name}
          facts={[shape == null ? "Part" : shape.part.name]}
          count={keys.length}
        />
      ),
    });
  };
  const moveItems: Move = (target, items) => {
    const { parts: moved, shapes: selectors } = membersOf(
      items.map((i) => String(i.key)),
    );
    const into = { parts: moved.filter((k) => k !== target), shapes: selectors };
    if (into.parts.length + into.shapes.length === 0) return [];
    actions.moveInto(into, target);
    return items;
  };
  const releaseShape = ({ entry }: PartShape) => actions.release([entry.selector]);
  const renameShape = ({ entry }: PartShape, name: string) =>
    set(path.data.drawing.markup, Spec.renameShape(markup, entry.selector, name));

  // namesOf returns the names of the parts and shapes of keys, as the tree shows them,
  // and what a status calls them.
  const namesOf = (keys: string[]) => {
    const names = keys.flatMap((k) => {
      const name = shapes.get(k)?.entry.name ?? parts.find((p) => p.key === k)?.name;
      return name == null ? [] : [name];
    });
    const single = names.length === 1;
    return {
      names,
      text: names.join("\n"),
      what: single ? "name" : `${names.length} names`,
      name: single ? names[0] : "",
    };
  };
  const copyProps = Clipboard.useItemCopy(() => {
    const copied = namesOf(selected);
    return copied.names.length === 0 ? null : copied;
  });

  const contextMenu = ({ keys }: Menu.ContextMenuMenuProps): ReactElement => {
    const picked = membersOf(keys);
    const single = keys.length === 1 && keys[0] !== WHOLE_DRAWING ? keys[0] : null;
    const copied = namesOf(keys);
    return (
      <ContextMenu.Menu>
        {picked.parts.length + picked.shapes.length === 0 ? (
          <Menu.Item itemKey="add" onClick={() => actions.make([])}>
            <Icon.Add />
            Add part
          </Menu.Item>
        ) : (
          <>
            {single != null && (
              <ContextMenu.RenameItem
                onClick={() => Text.edit(List.itemNameID(single))}
              />
            )}
            <Menu.Item
              itemKey="copy"
              shortcut={Shortcut.COPY_COMMAND}
              onClick={() => copy(copied.text, copied.what, copied.name)}
            >
              <Icon.Copy />
              Copy
            </Menu.Item>
            <Menu.Divider />
            <MenuItems members={picked} actions={actions} />
          </>
        )}
        <Menu.Divider />
        <ContextMenu.ReloadConsoleItem />
      </ContextMenu.Menu>
    );
  };

  const holds = (selectors: string[]) =>
    canvasHover != null && selectors.includes(canvasHover);
  return (
    <Group
      title="Parts"
      noun="part"
      count={parts.length}
      onAdd={() => actions.make([])}
      className={CSS.B("schematic-part-list")}
    >
      <Menu.ContextMenu menu={contextMenu} {...menuProps} />
      <Tree.Tree<string, record.Keyed<string>>
        {...tree}
        className={CSS.BE("schematic-part-list", "tree")}
        onContextMenu={menuProps.open}
        {...copyProps}
      >
        {({ key, ...props }) => {
          if (key === WHOLE_DRAWING)
            return <WholeItem key={key} {...props} onHover={onHover} />;
          const shape = shapes.get(key);
          if (shape != null)
            return (
              <ShapeItem
                key={key}
                {...props}
                shape={shape}
                lit={canvasHover === shape.entry.selector}
                onHover={onShapeHover}
                onRename={renameShape}
                onRemove={releaseShape}
                onDragStart={dragItems}
                onDragEnd={onDragEnd}
                onMove={moveItems}
              />
            );
          const part = parts.find((p) => p.key === key);
          return (
            <PartItem
              key={key}
              {...props}
              lit={!expanded.includes(key) && holds(part?.selectors ?? [])}
              onHover={onHover}
              onMove={moveItems}
              onRemove={(k) => actions.remove([k])}
              onDragStart={dragItems}
              onDragEnd={onDragEnd}
            />
          );
        }}
      </Tree.Tree>
    </Group>
  );
};
