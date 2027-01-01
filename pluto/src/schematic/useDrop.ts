// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DisconnectedError,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Status } from "@synnaxlabs/lyra/status";
import { uuid, xy } from "@synnaxlabs/x";
import { useReactFlow } from "@xyflow/react";

import { Channel } from "@/channel";
import { Drop } from "@/schematic/drop";
import { useAddNode } from "@/schematic/editor";
import { Group } from "@/schematic/group";
import { canDropHaulItem, filterHaulItems } from "@/schematic/haul";
import { Node } from "@/schematic/node";
import { useInsert, useRead, useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import type { Hits } from "@/schematic/useHits";
import { Synnax } from "@/synnax";
import { Diagram } from "@/vis/diagram";

// The space, in diagram pixels, between the tops of the symbols in a column.
const STEP = 90;

const specOf = async (
  client: Client,
  config: Node.Config,
): Promise<schematic.symbol.Spec | undefined> => {
  if (config.variant !== "symbol") return undefined;
  switch (config.spec.type) {
    case "builtin":
      return Node.BUILTINS.get(config.spec.name);
    case "custom":
      return (await client.schematics.symbols.retrieve({ key: config.spec.key })).data;
    case "missing":
      return undefined;
  }
};

interface UseDropChannelsParams {
  /** boxOf returns the box a node draws in, or null before it has one. */
  boxOf: Group.BoxOf;
  /** Called with the keys of the symbols that a drop makes or binds. */
  onSelectionChange?: (keys: string[]) => void;
}

/**
 * DropChannels drops the channels with the given keys on the schematic. On a symbol
 * that they fit, they bind it. Elsewhere, they make the symbols that
 * {@link Drop.symbolsOf} gives, in a column whose top left corner is at position. Each
 * symbol joins the container or the group with a layout that holds its top left corner.
 * The drop is one undo step, and it selects what it made or bound.
 * @param target - The key of the node under the pointer, if any.
 */
type DropChannels = (keys: channel.Key[], position: xy.XY, target?: string) => void;

/** @returns a function that drops channels on the schematic in scope. */
const useDropChannels = ({
  boxOf,
  onSelectionChange,
}: UseDropChannelsParams): DropChannels => {
  const read = useRead();
  const insert = useInsert();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const handleError = Status.useErrorHandler();

  const bindTarget = async (
    c: Client,
    target: string,
    channels: Drop.Channel[],
  ): Promise<boolean> => {
    const base = read()?.nodes.find((n) => n.key === target)?.config;
    if (base == null || !Node.isConfig(base)) return false;
    const next = Drop.fill(base, channels, await specOf(c, base));
    if (next == null) return false;
    dispatch(schematic.setChanged({ key: target, base, next }));
    onSelectionChange?.([target]);
    return true;
  };

  return (keys, position, target) =>
    handleError(async () => {
      if (client == null)
        throw new DisconnectedError("Cannot drop channels: no Core connected.");
      const retrieved = new Map(
        (await client.channels.retrieve(keys)).map((ch) => [ch.key, ch]),
      );
      const channels = keys.flatMap((k) => retrieved.get(k) ?? []);
      if (target != null && (await bindTarget(client, target, channels))) return;
      const held = read()?.nodes ?? [];
      const nodes = Drop.symbolsOf(channels).map((symbol, i) => {
        const at = xy.translate(position, { x: 0, y: i * STEP });
        const node = { ...symbol, key: uuid.create(), position: at };
        const parent = Group.containerAt(held, at, boxOf);
        return parent == null ? node : { ...node, parent };
      });
      if (nodes.length === 0) return;
      insert(nodes.map((node) => schematic.setNode({ node })));
      onSelectionChange?.(nodes.map((n) => n.key));
    }, "Failed to drop channels");
};

export interface UseDropParams extends UseDropChannelsParams {
  editable: boolean;
  hits: Hits;
  /** Called after each drop from outside the canvas. */
  onDrop: () => void;
}

/** useDrop takes the symbols and the channels that a person drops on the canvas. */
export const useDrop = ({
  editable,
  hits,
  boxOf,
  onDrop,
  onSelectionChange,
}: UseDropParams): Haul.UseDropTargetReturn => {
  const read = useRead();
  const addNode = useAddNode();
  const dropChannels = useDropChannels({ boxOf, onSelectionChange });
  const { screenToFlowPosition } = useReactFlow();
  const handleDrop = ({ items, event }: Haul.OnDropProps): Haul.Item[] => {
    const symbols = filterHaulItems(items);
    const channels = Channel.filterHaulItems(items);
    const dropped = [...symbols, ...channels];
    if (event == null) return dropped;
    const client = xy.construct(event);
    const position = xy.truncate(screenToFlowPosition(client), 0);
    // A part dropped inside a container or a group with a layout joins it.
    const parent = Group.containerAt(read()?.nodes ?? [], position, boxOf) ?? undefined;
    for (const { data } of symbols) addNode({ ...data, position, parent });
    if (channels.length > 0) {
      const target = event.target instanceof Element ? event.target : null;
      const node =
        hits.nodeInBox(target, client) ??
        target?.closest(Diagram.NODE_SELECTOR)?.getAttribute("data-id");
      dropChannels(
        channels.map((c) => c.key),
        position,
        node ?? undefined,
      );
    }
    onDrop();
    return dropped;
  };
  const dragging = Haul.useDraggingState();
  // In view mode, a drop could rebind the channel of a symbol that runs hardware.
  const props = Haul.useDropTarget({
    type: "Schematic",
    key: Scope.use(),
    canDrop: (props) =>
      editable && (canDropHaulItem(props) || Channel.canDropHaulItem(props)),
    onDrop: handleDrop,
  });
  if (!canDropHaulItem(dragging)) return props;
  // A symbol drags as its own drawing, which already shows where the drop places it.
  return { ...props, "data-droppable": undefined, "data-drag-over": undefined };
};
