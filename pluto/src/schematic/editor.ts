// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query, schematic, type Synnax as Client } from "@synnaxlabs/client";
import { type direction, xy } from "@synnaxlabs/x";
import { type InternalNode, useReactFlowStoreApi } from "@xyflow/react";

import { Mirror } from "@/schematic/mirror";
import { Node } from "@/schematic/node";
import { Order } from "@/schematic/order";
import { Placement } from "@/schematic/placement";
import { useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Synnax } from "@/synnax";
import { Diagram } from "@/vis/diagram";

export interface AddNodeProps<V extends Node.Variant = Node.Variant> {
  key: string;
  /**
   * Where the node goes. Without it, the canvas of the schematic lands the node in its
   * view and selects it, or the node goes to the origin when no canvas shows the
   * schematic.
   */
  position?: xy.XY;
  config: Node.Input<V>;
}

export const useAddNode = () => {
  const key = Scope.use();
  const dispatch = useSingleDispatch();
  const placement = Placement.useRegistry();

  return <V extends Node.Variant>({
    key: nodeKey,
    position,
    config: input,
  }: AddNodeProps<V>) => {
    const config: Node.Config = Node.createConfig(input);
    const land = position == null ? placement?.get(key) : undefined;
    if (land != null) return land({ key: nodeKey, config });
    dispatch(
      schematic.setNode({
        node: { key: nodeKey, position: position ?? xy.ZERO, config },
      }),
    );
  };
};

const customName = (client: Client, key: string): string | undefined => {
  const sym = client.schematics.symbols.watch(key).getCached();
  return query.isLive(sym) ? sym.name : undefined;
};

// The label a symbol takes on creation: a custom symbol's name, or its spec's label.
const defaultLabel = (client: Client, config: Node.Config): string | undefined => {
  if (config.variant !== "symbol") {
    const spec = Node.resolveSpec(config.variant);
    return spec.label ?? spec.name;
  }
  switch (config.spec.type) {
    case "builtin":
      return Node.builtInLabel(config.spec.name);
    case "custom":
      return customName(client, config.spec.key);
    case "missing":
      return undefined;
  }
};

/**
 * useChangeSymbol returns a callback that changes the given symbols to the symbol the
 * input names, dispatched as a single undoable step. A label that still reads the old
 * symbol's name takes the new symbol's name. A symbol node drops the bindings that
 * spec, the spec of its new symbol, orphans. Each node keeps the channels in its slots,
 * as {@link Node.changeConfig} moves them. The schematic drops each control key that
 * the new symbol cannot press.
 * @throws {Error} if the input names a symbol node and spec is unset.
 */
export const useChangeSymbol = () => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  return <V extends Node.Variant>(
    keys: readonly string[],
    input: Node.Input<V>,
    spec?: schematic.symbol.Spec,
  ) => {
    const s = client?.schematics.watch({ key }).getCached();
    if (client == null || !query.isLive(s)) return;
    const orphaned: schematic.ControlKey[] = [];
    const actions = keys.flatMap((k) => {
      const config = s.nodes.find((n) => n.key === k)?.config;
      if (config == null || !Node.isConfig(config))
        throw new Error(`Element ${k} is not a symbol`);
      if (input.variant === "symbol" && spec == null)
        throw new Error(`No spec to change ${k} to a symbol node`);
      const next: Node.Config = Node.changeConfig(config, input, spec);
      if (Node.symbolKey(next) === Node.symbolKey(config)) return [];
      if (
        "label" in config &&
        "label" in next &&
        config.label.label === defaultLabel(client, config)
      )
        next.label.label = defaultLabel(client, next) ?? next.label.label;
      orphaned.push(
        ...schematic.keyOrphans(s.controlKeys, k, next, spec?.interactions),
      );
      return schematic.setChanged({ key: k, base: config, next });
    });
    if (orphaned.length > 0)
      actions.push(
        schematic.set({
          path: ["control_keys"],
          value: s.controlKeys.filter((c) => !orphaned.includes(c)),
        }),
      );
    if (actions.length > 0) dispatch(actions);
  };
};

/**
 * useOrder returns a callback that moves the given selection to the front, to the back,
 * or one step, dispatched as one undoable step. Render it inside the schematic, where
 * it reads the boxes the symbols draw in.
 */
export const useOrder = (): ((keys: readonly string[], step: Order.Step) => void) => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const { nodesStore } = useReactFlowStoreApi();
  return (keys, step) => {
    const s = client?.schematics.watch({ key }).getCached();
    if (!query.isLive(s)) return;
    const { nodeLookup } = nodesStore.getState();
    const actions = Order.actions({
      doc: s,
      keys,
      step,
      rectOf: (k) => Diagram.internalNodeBox(nodeLookup.get(k) ?? null),
    });
    if (actions.length > 0) dispatch(actions);
  };
};

const drawnOf = (node: InternalNode | undefined): Mirror.Drawn => {
  if (node == null) return { box: Diagram.internalNodeBox(null), ports: [] };
  const { positionAbsolute, handleBounds } = node.internals;
  const handles = [...(handleBounds?.source ?? []), ...(handleBounds?.target ?? [])];
  return {
    box: Diagram.internalNodeBox(node),
    ports: handles.map((h) => ({
      key: h.id ?? "",
      at: xy.translate(positionAbsolute, {
        x: h.x + h.width / 2,
        y: h.y + h.height / 2,
      }),
    })),
  };
};

/**
 * useFlip returns a callback that flips the given selection along a direction,
 * dispatched as one undoable step. Render it inside the schematic, where it reads the
 * boxes the symbols draw in and where their ports sit.
 */
export const useFlip = (): ((
  keys: readonly string[],
  dir: direction.Direction,
) => void) => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const { nodesStore } = useReactFlowStoreApi();
  return (keys, dir) => {
    const s = client?.schematics.watch({ key }).getCached();
    if (!query.isLive(s)) return;
    const { nodeLookup } = nodesStore.getState();
    const actions = Mirror.actions({
      doc: s,
      keys,
      dir,
      drawnOf: (k) => drawnOf(nodeLookup.get(k)),
    });
    if (actions.length > 0) dispatch(actions);
  };
};
