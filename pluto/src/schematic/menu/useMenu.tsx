// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Menu as Base } from "@synnaxlabs/lyra/menu";
import type { xy } from "@synnaxlabs/x";
import { type MouseEvent, type ReactElement, type ReactNode, useState } from "react";

import { Edge } from "@/schematic/edge";
import { Group } from "@/schematic/group";
import { useLock } from "@/schematic/lock";
import {
  Context,
  type ContextValue,
  type OpenParams,
  type Pointed,
} from "@/schematic/menu/context";
import { targetOf } from "@/schematic/menu/target";
import { Node } from "@/schematic/node";
import {
  useAllEdges,
  useParentOf,
  usePinned,
  useRead,
  useReadConfig,
} from "@/schematic/queries";
import type { Select } from "@/schematic/select";
import { Tooltip } from "@/schematic/tooltip";
import type { Hits } from "@/schematic/useHits";
import { Diagram } from "@/vis/diagram";

const NODE_SELECTOR = ".react-flow__node";
const EDGE_SELECTOR = ".react-flow__edge";
const PANE_SELECTOR = ".react-flow__pane";

/** What the open menu acts on, set when it opens. */
interface Opened extends Pick<ContextValue, "target" | "keys" | "pointed" | "node"> {
  /** items go over the items of the menu. */
  items?: ReactNode;
}

const CANVAS: Opened = { target: "canvas", keys: [], pointed: null, node: null };

/** Edits are what the items of a menu do to the selection. */
export interface Edits extends Pick<
  ContextValue,
  "cut" | "copy" | "paste" | "duplicate" | "group" | "ungroup" | "remove"
> {}

interface BodyProps {
  editable: boolean;
  opened: Opened;
  selection: Select.Selection;
  edits: Edits;
  items: ReactElement;
}

const Body = ({
  editable,
  opened,
  selection,
  edits,
  items,
}: BodyProps): ReactElement => {
  const parentOf = useParentOf();
  const lines = useAllEdges();
  const pinned = usePinned();
  const lock = useLock();
  const { items: over, ...rest } = opened;
  const { keys } = opened;
  const value: ContextValue = {
    ...edits,
    ...rest,
    editable,
    select: (keys) => void selection.select(keys),
    selectAll: selection.all,
    selectKind: selection.kind,
    locked: editable && Group.isLocked({ keys, parentOf, lines, pinned }),
    toggleLock: () => lock.toggle(keys),
    unlockAll: lock.unlockAll,
  };
  return (
    <Base.Menu gap="small">
      <Context value={value}>
        {over}
        {over != null && <Base.Divider />}
        {items}
      </Context>
    </Base.Menu>
  );
};

// The line of a press, with the corner and the copy of its label that the press hit.
const pointedOf = (target: Element | null, edge: string, client: xy.XY): Pointed => {
  const indexOf = (attribute: string): number | null => {
    const value = target?.closest(`[${attribute}]`)?.getAttribute(attribute);
    return value == null ? null : Number(value);
  };
  return {
    edge,
    client,
    corner: indexOf(Edge.Segmented.CORNER_ATTRIBUTE),
    copy: indexOf(Edge.Segmented.LABEL_ATTRIBUTE),
  };
};

export interface UseMenuParams {
  editable: boolean;
  /** items are the items of the menu. Without them, nothing opens the menu. */
  items?: ReactElement;
  selection: Select.Selection;
  hits: Hits;
  edits: Edits;
}

export interface UseMenuReturn {
  open: (params: OpenParams) => void;
  onContextMenu: (e: MouseEvent) => void;
  /** menu is the menu itself, to render inside the diagram. */
  menu: ReactElement;
}

/** useMenu gives the canvas its context menu. */
export const useMenu = ({
  editable,
  items,
  selection,
  hits,
  edits,
}: UseMenuParams): UseMenuReturn => {
  const read = useRead();
  const readConfig = useReadConfig();
  const base = Base.useContextMenu();
  const [opened, setOpened] = useState(CANVAS);
  Tooltip.useHidden(base.visible);

  const openOn = (keys: string[], rest: Partial<Opened>): void => {
    const { nodes, edges: lines } = read() ?? { nodes: [], edges: [] };
    const parentOf = Group.buildParentOf(nodes);
    const target = targetOf({ selected: keys, readConfig, parentOf, lines });
    setOpened({ ...CANVAS, ...rest, target, keys });
  };

  const open = ({ keys, at, items: over }: OpenParams): void => {
    if (items == null) return;
    openOn(keys, { items: over });
    base.open(at);
  };

  // The menu acts on what the person clicked: a node or line outside the selection
  // replaces it, and the empty canvas clears it. Empty space in the box around a
  // selection keeps it. In view mode, it acts on the symbol under the pointer.
  const onContextMenu = (e: MouseEvent): void => {
    const target = e.target instanceof Element ? e.target : null;
    const client = { x: e.clientX, y: e.clientY };
    const inBox = target?.closest(Diagram.BOX_SELECTOR) != null;
    const onPane = target?.closest(PANE_SELECTOR) != null;
    const hit = inBox
      ? hits.itemAt(client)
      : (target
          ?.closest(`${EDGE_SELECTOR}, ${NODE_SELECTOR}`)
          ?.getAttribute("data-id") ?? null);
    const locked =
      editable && (hit != null || onPane) ? hits.pinnedAt(client, hit) : null;
    const key = locked ?? hit;
    const config = key == null ? undefined : readConfig(key);
    const node = config != null && Node.isConfig(config) ? key : null;
    if (!editable) {
      const symbol = Node.GroupBox.isConfig(config) ? null : node;
      setOpened(
        symbol == null
          ? CANVAS
          : { ...CANVAS, target: "symbol", keys: [symbol], node: symbol },
      );
    } else {
      const current = selection.ref.current;
      let keys = current;
      if (key != null && !current.includes(key)) keys = selection.unitOf(key);
      else if (key == null && !inBox && onPane) keys = [];
      if (keys !== current && (keys.length > 0 || current.length > 0))
        selection.select(keys);
      const hitConfig = hit == null ? undefined : readConfig(hit);
      const onLine = hit != null && hitConfig != null && !Node.isConfig(hitConfig);
      openOn(keys, { node, pointed: onLine ? pointedOf(target, hit, client) : null });
    }
    if (items != null) base.open(e);
  };

  const renderMenu = (): ReactElement | null =>
    items == null ? null : (
      <Body
        editable={editable}
        opened={opened}
        selection={selection}
        edits={edits}
        items={items}
      />
    );

  return {
    open,
    onContextMenu,
    menu: <Base.ContextMenu {...base} menu={renderMenu} />,
  };
};
