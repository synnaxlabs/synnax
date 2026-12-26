// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";

import { schematic } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Haul } from "@synnaxlabs/lyra/haul";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Menu as LyraMenu } from "@synnaxlabs/lyra/menu";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, type dimensions, unique, xy } from "@synnaxlabs/x";
import { type IsValidConnection, useReactFlowStoreApi } from "@xyflow/react";
import {
  type MouseEvent,
  type ReactElement,
  type ReactNode,
  type Ref,
  useId,
  useImperativeHandle,
  useRef,
  useState,
} from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { isAssembly } from "@/schematic/assembly/actions";
import { useClipboard } from "@/schematic/clipboard";
import { Commands } from "@/schematic/Commands";
import { Control } from "@/schematic/control";
import { Diagram, FocusContext, MultiContext, SnapContext } from "@/schematic/Diagram";
import { DimensionGrips } from "@/schematic/DimensionGrips";
import { Edge } from "@/schematic/edge";
import { useAddNode } from "@/schematic/editor";
import { Gesture } from "@/schematic/gesture";
import { Group } from "@/schematic/group";
import { canDropHaulItem, filterHaulItems } from "@/schematic/haul";
import { Lens } from "@/schematic/lens";
import { LineHover } from "@/schematic/LineHover";
import { useLock } from "@/schematic/lock";
import { Menu } from "@/schematic/menu";
import { Node } from "@/schematic/node";
import { Placement } from "@/schematic/placement";
import { port } from "@/schematic/port";
import {
  useAllConfigs,
  useAllEdges,
  useAllNodes,
  useGroup,
  useParentOf,
  usePinned,
  useRedo,
  useSingleDispatch,
  useUndo,
  useUngroup,
} from "@/schematic/queries";
import { Select } from "@/schematic/select";
import { SelectionClicks } from "@/schematic/SelectionClicks";
import { useKey } from "@/schematic/Suspended";
import { Tooltip } from "@/schematic/tooltip";
import { useConvert } from "@/schematic/useConvert";
import { useDropChannels } from "@/schematic/useDropChannels";
import { useDuplicate } from "@/schematic/useDuplicate";
import type { Hits } from "@/schematic/useHits";
import { Diagram as BaseDiagram } from "@/vis/diagram";
import { fade } from "@/vis/fade/aether";

/** SelectionOptions tell how a selection came about. */
export interface SelectionOptions {
  /** Whether the selection is a node that the canvas landed after an add. */
  placed?: boolean;
}

export interface SchematicProps extends Omit<
  BaseDiagram.DiagramProps,
  | "dragHandleSelector"
  | "nodes"
  | "edges"
  | "onNodesChange"
  | "onEdgesChange"
  | "onChange"
  | "onSelectionChange"
  | "onNodeDragStop"
  | "onSelectionDragStart"
  | "onSelectionDragStop"
> {
  onSelectionChange?: (selected: string[], options?: SelectionOptions) => void;
  /**
   * The items of the context menu, built from the parts in `Schematic.Menu` and the
   * caller's own. Each part reads what the menu acts on from
   * `Schematic.Menu.useContext`. With no menu, a right click opens nothing.
   */
  menu?: ReactElement;
  /** Rendered as a centered overlay when the schematic has no nodes. */
  emptyContent?: ReactElement;
  /** Hides the tooltip that shows a symbol's configuration on hover. */
  tooltipsDisabled?: boolean;
  /**
   * What stays bright while the schematic is not edited: everything, what is active, or
   * what a person controls. Defaults to everything.
   */
  lens?: Lens.Key;
}

/** Dragged is what a drag stop tells of each node that it moved. */
interface Dragged {
  id: string;
  measured?: { width?: number; height?: number };
}

interface Hovered {
  nodeKey: string;
  anchor: HTMLElement;
}

/** What the open menu acts on, set when it opens. */
interface Opened {
  target: Menu.Target;
  keys: string[];
  pointed: Menu.Pointed | null;
  node: string | null;
  /** items go over the items of the menu. */
  items: ReactNode;
}

const [SelectContext, useSelectContext] = context.create<(keys: string[]) => string[]>({
  displayName: "Schematic.SelectContext",
  providerName: "Schematic.Schematic",
});

/**
 * @returns a function that selects the keys and the lines that their groups hold, as a
 * selection on the canvas does, and returns the keys it selects. Call it from a child
 * of the schematic.
 */
export const useSelect = (): ((keys: string[]) => string[]) =>
  useSelectContext("Schematic.useSelect");

/** Convert puts tees at the shared connection points of a schematic a person edits. */
const Convert = (): null => {
  useConvert();
  return null;
};

/** Measured holds what only the diagram measures of each node. */
interface Measured {
  /** portsOf returns the handles of a node and where they meet pipes. */
  portsOf: (node: string) => BaseDiagram.Port[];
  /** sizeOf returns the size a node draws at, or null before it has one. */
  sizeOf: (node: string) => dimensions.Dimensions | null;
}

/** Measures gives the schematic what the diagram measures of each node. Render it
 * inside the diagram. */
const Measures = ({ ref }: { ref: Ref<Measured> }): null => {
  const { nodesStore } = useReactFlowStoreApi();
  useImperativeHandle(
    ref,
    () => ({
      portsOf: (node) => {
        const internals = nodesStore.getState().nodeLookup.get(node)?.internals;
        return internals == null ? [] : BaseDiagram.portsOf(internals);
      },
      sizeOf: (node) => {
        const measured = nodesStore.getState().nodeLookup.get(node)?.measured;
        if (measured?.width == null || measured.height == null) return null;
        return { width: measured.width, height: measured.height };
      },
    }),
    [nodesStore],
  );
  return null;
};

type SymbolTooltipProps = Pick<Tooltip.PanelProps, "anchor" | "config">;

const SymbolTooltip = ({ anchor, config }: SymbolTooltipProps): ReactElement => (
  <Tooltip.Panel
    anchor={anchor}
    config={config}
    stateChannels={Node.channelsOf(config)}
    commandChannels={Node.useCommandChannels(config)}
  />
);

const LENS_FILTER = CSS.variable("lens-filter");
const LENS_INVERT = CSS.variable("lens-invert");
const LENS_SATURATION = CSS.variable("lens-saturation");
const LENS_STRENGTH = CSS.variable("lens-strength");
const DRAG_HANDLE_SELECTOR = `.${Node.Grid.DRAG_HANDLE_CLASS}`;
const CONTROL_ICON_SELECTOR = `.${Control.ICON_CLASS}`;
const NODE_SELECTOR = ".react-flow__node";
const EDGE_SELECTOR = ".react-flow__edge";
const PANE_SELECTOR = ".react-flow__pane";

export const Schematic = ({
  className,
  viewport,
  onDoubleClick,
  onNodeDoubleClick,
  onSelectionChange,
  selected,
  menu,
  editable,
  emptyContent,
  tooltipsDisabled = false,
  lens = "all",
  children,
  ...props
}: SchematicProps): ReactElement => {
  const key = useKey();
  const ground = Theming.use().colors.gray.l0;
  // WebKit keeps the last drawing of a symbol when only the content of its filter
  // changes, so each ground gets its own id.
  const lensFilterID = `${useId()}${color.hex(ground).slice(1)}`;
  const nodes = useAllNodes();
  const nodesRef = useSyncedRef(nodes);
  const edges = useAllEdges();
  const edgesRef = useSyncedRef(edges);
  const configs = useAllConfigs();
  const configsRef = useSyncedRef(configs);
  const selectedRef = useSyncedRef(selected);
  const parentOf = useParentOf();
  const parentOfRef = useSyncedRef(parentOf);
  const pinned = usePinned();
  const pinnedRef = useSyncedRef(pinned);
  // The group a person is inside after a double-click on one of its members. It holds
  // only while the selection stays inside the group.
  const [focus, setFocus] = useState<string | null>(null);
  const focused = Group.focusOf(focus, selected ?? [], parentOf);
  const focusRef = useSyncedRef(focused);
  const dispatch = useSingleDispatch();

  // Every selection the schematic makes takes the lines its groups hold, and keeps the
  // focus only while the selection stays inside it.
  const select = (keys: string[], nextFocus?: string | null): string[] => {
    const next = Group.withLines(keys, parentOfRef.current, edgesRef.current);
    const f = nextFocus === undefined ? focusRef.current : nextFocus;
    setFocus(Group.focusOf(f, next, parentOfRef.current));
    onSelectionChange?.(next);
    return next;
  };

  // A drag on a member moves what it belongs to, and a group box refits to its members.
  // The retarget reads the selection and the focused group, which the dispatch
  // preprocess cannot see.
  const handleNodesChange = (changes: BaseDiagram.NodeChange[]) =>
    dispatch(
      Gesture.nodeChangesToActions(
        Group.retargetMoves({
          changes,
          nodes: nodesRef.current,
          parentOf: parentOfRef.current,
          selected: new Set(selectedRef.current),
          focus: focusRef.current,
        }),
      ),
    );

  const handleEdgesChange = (changes: BaseDiagram.EdgeChange[]) =>
    dispatch(Gesture.edgeChangesToActions(changes));

  const measuredRef = useRef<Measured>(null);
  const isValidConnection: IsValidConnection = (c) => {
    const portsOf = (node: string) => measuredRef.current?.portsOf(node) ?? [];
    const target = { node: c.target, param: c.targetHandle ?? "" };
    const source = { node: c.source, param: c.sourceHandle ?? "" };
    return (
      port.free(edgesRef.current, c.source, target, portsOf(c.target)) &&
      port.free(edgesRef.current, c.target, source, portsOf(c.source))
    );
  };

  // A lock keeps its items through a delete.
  const handleDelete = ({ nodes, edges }: BaseDiagram.SelectionKeys) => {
    const free = (key: string) => !pinnedRef.current.has(key);
    const actions = [
      ...nodes.filter(free).map((key) => schematic.removeNode({ key })),
      ...edges.filter(free).map((key) => schematic.removeEdge({ key })),
    ];
    if (actions.length > 0) dispatch(actions);
  };

  const handleAddNode = useAddNode();
  const ref = useRef<HTMLDivElement>(null);
  const viewportRef = useSyncedRef(viewport);
  const calculateCursorPosition = (cursor: xy.Crude) => {
    if (ref.current == null) return xy.ZERO;
    return BaseDiagram.calculateCursorPosition(
      box.construct(ref.current),
      cursor,
      viewportRef.current,
    );
  };
  // An add from outside the canvas gives it the focus, so its keys act on the add.
  const focusCanvas = () => {
    const el = ref.current;
    if (el == null || el.contains(document.activeElement)) return;
    el.focus({ preventScroll: true });
  };

  const hitsRef = useRef<Hits>(null);
  // The box around a selection covers its items, so a press in the box finds the node
  // under it by position.
  const nodeInBox = (target: Element | null, client: xy.XY): string | null => {
    if (target?.closest(BaseDiagram.BOX_SELECTOR) == null) return null;
    const key = hitsRef.current?.itemAt(client) ?? null;
    return key != null && nodesRef.current.some((n) => n.key === key) ? key : null;
  };

  const dropChannels = useDropChannels({ onSelectionChange });
  const handleDrop = ({ items, event }: Haul.OnDropProps): Haul.Item[] => {
    const valid = filterHaulItems(items);
    const channels = Channel.filterHaulItems(items);
    if (event == null) return [...valid, ...channels];
    const position = xy.truncate(calculateCursorPosition(event), 0);
    // A part dropped inside a container joins it.
    const parent = Group.containerAt(nodesRef.current, position) ?? undefined;
    valid.forEach(({ data }) => handleAddNode({ ...data, position, parent }));
    if (channels.length > 0) {
      const target = event.target instanceof Element ? event.target : null;
      const node =
        nodeInBox(target, { x: event.clientX, y: event.clientY }) ??
        target?.closest(NODE_SELECTOR)?.getAttribute("data-id");
      dropChannels(
        channels.map((c) => c.key),
        position,
        node ?? undefined,
      );
    }
    focusCanvas();
    return [...valid, ...channels];
  };

  // In view mode, a drop could rebind the channel of a symbol that runs hardware.
  const dropProps = Haul.useDropTarget({
    type: "Schematic",
    key,
    canDrop: (props) =>
      editable && (canDropHaulItem(props) || Channel.canDropHaulItem(props)),
    onDrop: handleDrop,
  });

  // Inside a group, Escape selects the whole group and leaves it. With nothing
  // selected, Escape goes on to the next area.
  const hasSelection = (selected?.length ?? 0) > 0;
  const handleClearSelection = () => {
    const f = focusRef.current;
    if (f == null) select([]);
    else
      select(
        Group.withMembers([f], parentOfRef.current),
        parentOfRef.current.get(f) ?? null,
      );
  };
  const handleSelectAll = () => {
    const free = ({ key }: { key: string }) => !pinnedRef.current.has(key);
    select([
      ...nodesRef.current.filter(free).map((n) => n.key),
      ...edgesRef.current.filter(free).map((e) => e.key),
    ]);
  };
  const { undo } = useUndo();
  const { redo } = useRedo();

  const handleClipboardSelect = (keys: string[]) => select(keys, null);
  const clipboard = useClipboard({
    selected,
    onCut: handleClipboardSelect,
    onPaste: handleClipboardSelect,
    container: ref,
    sizeOf: (node) => measuredRef.current?.sizeOf(node) ?? null,
  });
  const { onCopy, onCut, onPaste, copy, cut, paste } = clipboard;

  const placerRef = useRef<Placement.PlacerHandle>(null);
  const handlePlace = (key: string) => {
    onSelectionChange?.(Group.withMembers([key], parentOfRef.current), {
      placed: true,
    });
    focusCanvas();
  };
  const duplicating = useDuplicate({
    selected: selectedRef,
    copy: clipboard.duplicate,
    besideOf: (keys) => placerRef.current?.besideOf(keys) ?? null,
  });

  const group = useGroup();
  const ungroup = useUngroup();
  // The new group holds every line between its members, though parentOf does not list
  // it yet. A locked selection does not group, as its menu offers no Group.
  const handleGroup = () => {
    const current = selectedRef.current ?? [];
    const locked = Group.isLocked({
      keys: current,
      parentOf: parentOfRef.current,
      lines: edgesRef.current,
      pinned: pinnedRef.current,
    });
    if (locked) return;
    const selection = group(current);
    if (selection == null) return;
    const held = new Set(selection);
    const lines = edgesRef.current
      .filter((e) => held.has(e.source.node) && held.has(e.target.node))
      .map((e) => e.key);
    select([...selection, ...lines], null);
  };
  const handleUngroup = () => {
    const free = (selectedRef.current ?? []).filter((k) => !pinnedRef.current.has(k));
    const freed = ungroup(free);
    if (freed != null) select(freed, null);
  };

  const isJunction = (key: string): boolean => {
    const config = configsRef.current[key];
    return config != null && Node.isConfig(config) && Node.isJunction(config);
  };

  // A press on a member takes its whole group, or inside a group the item of the group
  // that holds it. A junction is a grip of its lines, so a press takes it alone.
  const closureOf = (keys: string[]): string[] => {
    const junctions = keys.filter(isJunction);
    const rest = keys.filter((k) => !isJunction(k));
    return unique.unique([
      ...Group.closure(rest, parentOfRef.current, focusRef.current),
      ...junctions,
    ]);
  };

  // Delete, copy, and cut then cover the whole group.
  const handleSelectionChange = (keys: string[]) => select(closureOf(keys));

  // In a selection of several items, a click on one keeps only it (its whole group for
  // a member), and a Shift-click takes it out or adds it. A click on empty space inside
  // the selection box clears the selection, as anywhere on the canvas.
  const handleSelectionClick = (
    item: string | null,
    shift: boolean,
    inBox: boolean,
    before: readonly string[],
  ): boolean => {
    const current = selectedRef.current ?? [];
    const units = Group.unitsOf(current, parentOfRef.current, edgesRef.current);
    const multi = units.length > 1;
    if (!shift && !multi && item != null && before.includes(item)) {
      const parent = parentOfRef.current.get(item);
      if (
        parent != null &&
        before.includes(parent) &&
        isAssembly(configsRef.current[parent])
      ) {
        const drilled = Group.drillIn(
          item,
          parentOfRef.current,
          Group.lockedOf(nodesRef.current),
        );
        if (drilled != null) {
          select(drilled, parent);
          return true;
        }
      }
    }
    if (!inBox && (!multi || item == null || !current.includes(item))) return false;
    if (item == null) {
      if (!shift) select([]);
      return true;
    }
    const unit = Group.withLines(
      closureOf([item]),
      parentOfRef.current,
      edgesRef.current,
    );
    if (!shift) select(unit);
    else if (unit.every((k) => current.includes(k)))
      select(current.filter((k) => !unit.includes(k)));
    else select([...current, ...unit]);
    return true;
  };

  // A double-click on a grouped member puts the person inside its group, with only that
  // member selected.
  const handleNodeDoubleClick: NonNullable<
    BaseDiagram.DiagramProps["onNodeDoubleClick"]
  > = (e, node) => {
    if (editable) {
      const drilled = Group.drillIn(
        node.id,
        parentOfRef.current,
        Group.lockedOf(nodesRef.current),
      );
      if (drilled != null) select(drilled, parentOfRef.current.get(node.id) ?? null);
    }
    onNodeDoubleClick?.(e, node);
  };

  const [hovered, setHovered] = useState<Hovered | null>(null);
  // The control icon is inside the node, so moves over it close the tooltip instead.
  const handleNodeMouseMove: NonNullable<
    BaseDiagram.DiagramProps["onNodeMouseMove"]
  > = (e, node) => {
    const { target, currentTarget: anchor } = e;
    // Moves over a dialog of the node reach it, though the dialog portals out of it.
    const inside = target instanceof Element && anchor.contains(target);
    const overControl = inside && target.closest(CONTROL_ICON_SELECTOR) != null;
    setHovered((prev) => {
      if (!inside || overControl || !(anchor instanceof HTMLElement)) return null;
      if (prev?.nodeKey === node.id) return prev;
      return { nodeKey: node.id, anchor };
    });
  };
  const clearHovered = () => setHovered(null);
  const handleNodeDragStart: NonNullable<
    BaseDiagram.DiagramProps["onNodeDragStart"]
  > = (e, _node, dragged) => {
    clearHovered();
    duplicating.onDragStart(dragged, { copy: e.altKey });
  };
  // A drag puts each part it moves in the container where the part lands, or takes it
  // out of the container it left, in the undo step of the drag.
  const settle = (dragged: readonly Dragged[]) => {
    const sizes = new Map(dragged.map((n) => [n.id, n.measured]));
    const positions = new Map(nodesRef.current.map((n) => [n.key, n.position]));
    const actions = Group.settleActions({
      nodes: nodesRef.current,
      moved: dragged.map((n) => n.id),
      centerOf: (key) => {
        const size = sizes.get(key);
        const at = positions.get(key);
        if (size?.width == null || size.height == null || at == null) return null;
        return { x: at.x + size.width / 2, y: at.y + size.height / 2 };
      },
    });
    if (actions.length > 0) dispatch(actions);
    duplicating.onDragStop();
  };
  const handleNodeDragStop: NonNullable<BaseDiagram.DiagramProps["onNodeDragStop"]> = (
    _,
    __,
    dragged,
  ) => settle(dragged);
  const handleSelectionDragStop: NonNullable<
    BaseDiagram.DiagramProps["onSelectionDragStop"]
  > = (_, dragged) => settle(dragged);
  // A drag of the selection box is one undo step too, and ⌥ does not copy it.
  const handleSelectionDragStart: NonNullable<
    BaseDiagram.DiagramProps["onSelectionDragStart"]
  > = (_, dragged) => duplicating.onDragStart(dragged, { copy: false });
  const [hiders, setHiders] = useState(0);
  const hideTooltip: Tooltip.Hide = () => {
    setHiders((n) => n + 1);
    return () => setHiders((n) => n - 1);
  };
  const hoveredConfig = hovered == null ? undefined : configs[hovered.nodeKey];

  const handleSelectKind = () =>
    select(
      Select.sameKind({
        nodes: nodesRef.current,
        edges: edgesRef.current,
        selected: selectedRef.current ?? [],
        pinned: pinnedRef.current,
      }),
    );

  // The menu deletes the selection as the delete key does.
  const handleDeleteSelected = () => {
    const keys = new Set(selectedRef.current);
    handleDelete({
      nodes: nodesRef.current.filter((n) => keys.has(n.key)).map((n) => n.key),
      edges: edgesRef.current.filter((e) => keys.has(e.key)).map((e) => e.key),
    });
    select([]);
  };

  const lock = useLock();
  const handleToggleLock = () => lock.toggle(selectedRef.current ?? []);

  const contextMenu = LyraMenu.useContextMenu();
  const [opened, setOpened] = useState<Opened | null>(null);
  const targetOfSelection = (keys: string[]): Menu.Target =>
    Menu.targetOf({
      selected: keys,
      configs: configsRef.current,
      parentOf: parentOfRef.current,
      lines: edgesRef.current,
    });

  // A lock lets presses through its items, so a right-click on one finds it by
  // position. It counts when the press reached the canvas, or the box of a group that
  // holds it.
  const pinnedAt = (client: xy.XY, hit: string | null): string | null => {
    if (!editable) return null;
    const key = hitsRef.current?.pinnedAt(client) ?? null;
    if (key == null || key === hit) return null;
    if (hit != null && !Group.isInside(key, hit, parentOfRef.current)) return null;
    return key;
  };

  // React Flow reports no node under a lock or the selection box, so the arrange keys
  // find the node under the pointer by position.
  const pointedAt = (client: xy.XY, hit: string | null): string | null =>
    pinnedAt(client, hit) ??
    (hit == null && editable
      ? nodeInBox(document.elementFromPoint(client.x, client.y), client)
      : null);

  // The menu acts on what the person clicked: a node or line outside the selection
  // replaces it, and the empty canvas clears it. Empty space in the box around a
  // selection keeps it. In view mode, it acts on the symbol under the pointer.
  const handleContextMenu = (e: MouseEvent): void => {
    const target = e.target instanceof Element ? e.target : null;
    const client = { x: e.clientX, y: e.clientY };
    const inBox = target?.closest(BaseDiagram.BOX_SELECTOR) != null;
    const hit = inBox
      ? (hitsRef.current?.itemAt(client) ?? null)
      : (target
          ?.closest(`${EDGE_SELECTOR}, ${NODE_SELECTOR}`)
          ?.getAttribute("data-id") ?? null);
    const onCanvas = hit != null || target?.closest(PANE_SELECTOR) != null;
    const key = (onCanvas ? pinnedAt(client, hit) : null) ?? hit;
    const edge = edgesRef.current.some((line) => line.key === hit) ? hit : null;
    const corner = target
      ?.closest(`[${Edge.Segmented.CORNER_ATTRIBUTE}]`)
      ?.getAttribute(Edge.Segmented.CORNER_ATTRIBUTE);
    const copy = target
      ?.closest(`[${Edge.Segmented.LABEL_ATTRIBUTE}]`)
      ?.getAttribute(Edge.Segmented.LABEL_ATTRIBUTE);
    const pointed =
      edge == null
        ? null
        : {
            edge,
            client,
            corner: corner == null ? null : Number(corner),
            copy: copy == null ? null : Number(copy),
          };
    if (!editable) {
      const config = key == null ? undefined : configsRef.current[key];
      const symbol =
        key != null &&
        config != null &&
        Node.isConfig(config) &&
        config.variant !== Node.GroupBox.VARIANT;
      setOpened({
        target: symbol ? "symbol" : "canvas",
        keys: symbol ? [key] : [],
        pointed: null,
        node: symbol ? key : null,
        items: null,
      });
    } else {
      const current = selectedRef.current ?? [];
      let keys = current;
      if (key != null && !current.includes(key)) {
        // A locked item is what its lock holds, even inside a group that is not locked.
        const unit = pinnedRef.current.has(key)
          ? Group.withMembers(
              [
                Group.lockHolderOf(
                  key,
                  parentOfRef.current,
                  Group.lockedOf(nodesRef.current),
                ),
              ],
              parentOfRef.current,
            )
          : closureOf([key]);
        keys = Group.withLines(unit, parentOfRef.current, edgesRef.current);
      } else if (key == null && !inBox && target?.closest(PANE_SELECTOR) != null)
        keys = [];
      if (keys !== current && (keys.length > 0 || current.length > 0)) select(keys);
      const pointedConfig = key == null ? undefined : configsRef.current[key];
      const node = pointedConfig != null && Node.isConfig(pointedConfig) ? key : null;
      setOpened({ target: targetOfSelection(keys), keys, pointed, node, items: null });
    }
    if (menu != null) contextMenu.open(e);
  };

  const openMenu = ({ keys, at, items }: Menu.OpenParams) => {
    if (menu == null) return;
    setOpened({
      target: targetOfSelection(keys),
      keys,
      pointed: null,
      node: null,
      items,
    });
    contextMenu.open(at);
  };

  const handleOpenMenu = (keys: string[], at: xy.XY) => openMenu({ keys, at });

  const menuContext: Menu.ContextValue = {
    editable,
    target: opened?.target ?? "canvas",
    keys: opened?.keys ?? [],
    pointed: opened?.pointed ?? null,
    node: opened?.node ?? null,
    select: (keys) => select(keys),
    selectAll: handleSelectAll,
    selectKind: handleSelectKind,
    cut,
    copy,
    paste,
    duplicate: duplicating.duplicate,
    group: handleGroup,
    ungroup: handleUngroup,
    remove: handleDeleteSelected,
    locked:
      editable === true &&
      Group.isLocked({ keys: opened?.keys ?? [], parentOf, lines: edges, pinned }),
    toggleLock: () => lock.toggle(opened?.keys ?? []),
    unlockAll: lock.unlockAll,
  };

  const renderMenu = (): ReactElement => (
    <LyraMenu.Menu gap="small">
      <Menu.Context value={menuContext}>
        {opened?.items}
        {opened?.items != null && <LyraMenu.Divider />}
        {menu}
      </Menu.Context>
    </LyraMenu.Menu>
  );
  const handleSelect = (keys: string[]) => select(keys);

  const multi =
    editable === true && Group.unitsOf(selected ?? [], parentOf, edges).length > 1;

  return (
    <Tooltip.HideProvider value={hideTooltip}>
      <FocusContext value={focused ?? undefined}>
        <SnapContext value={props.snap}>
          <MultiContext value={multi}>
            <Lens.Provider lens={editable === true ? "all" : lens}>
              <Control.Focus />
              <Diagram
                ref={ref}
                className={CSS.cls(
                  CSS.B("schematic"),
                  multi && CSS.BM("schematic", "multi"),
                  className,
                )}
                style={{
                  [LENS_FILTER]: `url(#${lensFilterID})`,
                  [LENS_INVERT]: color.isLight(ground) ? 1 : 0,
                  [LENS_SATURATION]: fade.SATURATION,
                  [LENS_STRENGTH]: fade.STRENGTH,
                }}
                dragHandleSelector={DRAG_HANDLE_SELECTOR}
                onNodesChange={handleNodesChange}
                onEdgesChange={handleEdgesChange}
                viewport={viewport}
                onSelectionChange={handleSelectionChange}
                edgesReconnectable={false}
                elevateNodesOnSelect={false}
                isValidConnection={isValidConnection}
                onDelete={handleDelete}
                editable={editable}
                onDoubleClick={onDoubleClick}
                onNodeDoubleClick={handleNodeDoubleClick}
                onNodeMouseMove={handleNodeMouseMove}
                onNodeMouseLeave={clearHovered}
                onNodeDragStart={handleNodeDragStart}
                onNodeDragStop={handleNodeDragStop}
                onSelectionDragStart={handleSelectionDragStart}
                onSelectionDragStop={handleSelectionDragStop}
                onContextMenu={handleContextMenu}
                pointedNode={pointedAt}
                isJunction={isJunction}
                onCopy={onCopy}
                onCut={onCut}
                onPaste={onPaste}
                nodes={editable === true ? Group.pinNodes(nodes, pinned) : nodes}
                edges={editable === true ? Group.pinLines(edges, pinned) : edges}
                selected={selected}
                {...dropProps}
                {...props}
              >
                <Placement.Placer ref={placerRef} onLand={handlePlace} />
                <Measures ref={measuredRef} />
                <Commands
                  onSelectAll={handleSelectAll}
                  onDuplicate={duplicating.duplicate}
                  onSelectKind={handleSelectKind}
                  onClearSelection={hasSelection ? handleClearSelection : undefined}
                  onUndo={undo}
                  onRedo={redo}
                  onGroup={handleGroup}
                  onUngroup={handleUngroup}
                  onToggleLock={handleToggleLock}
                  editable={editable}
                  menuKeys={editable ? (selected ?? []) : []}
                  onOpenMenu={menu == null ? undefined : handleOpenMenu}
                />
                {editable && selected != null && <DimensionGrips selected={selected} />}
                <SelectionClicks
                  selected={selected}
                  ref={hitsRef}
                  editable={editable === true}
                  onClick={handleSelectionClick}
                />
                <SelectContext value={handleSelect}>
                  <Menu.OpenContext value={openMenu}>{children}</Menu.OpenContext>
                </SelectContext>
                {editable && <Convert />}
                <Lens.Filter id={lensFilterID} ground={ground} />
                {!editable && lens !== "all" && <LineHover />}
                {!editable &&
                  !tooltipsDisabled &&
                  hiders === 0 &&
                  hovered != null &&
                  !contextMenu.visible &&
                  hoveredConfig != null &&
                  Node.isConfig(hoveredConfig) && (
                    <SymbolTooltip
                      key={hovered.nodeKey}
                      anchor={hovered.anchor}
                      config={hoveredConfig}
                    />
                  )}
                {nodes.length === 0 && emptyContent != null && (
                  <Flex.Box center className={CSS.BE("schematic", "empty")}>
                    {emptyContent}
                  </Flex.Box>
                )}
                <LyraMenu.ContextMenu {...contextMenu} menu={renderMenu} />
              </Diagram>
            </Lens.Provider>
          </MultiContext>
        </SnapContext>
      </FocusContext>
    </Tooltip.HideProvider>
  );
};
