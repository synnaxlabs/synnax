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

import { placement as place } from "@/schematic/assembly/actions";
import { Edge } from "@/schematic/edge";
import { renameElement } from "@/schematic/element";
import { Mirror } from "@/schematic/mirror";
import { Node } from "@/schematic/node";
import { Order } from "@/schematic/order";
import { Placement } from "@/schematic/placement";
import { useSingleDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { Straighten } from "@/schematic/straighten";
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
  /** Defaults to the name that the symbol gives a new node. */
  name?: string;
  config: Node.Input<V>;
  /** parent is the group that holds the node, if any. */
  parent?: string;
}

// The name of a custom symbol comes from the client, as its node holds only its key.
const defaultName = (
  client: Client | null,
  config: Node.Config,
): string | undefined => {
  if (config.variant !== "symbol" || config.spec.type !== "custom")
    return Node.defaultName(config);
  const sym = client?.schematics.symbols.watch(config.spec.key).getCached();
  return Node.defaultName(config, query.isLive(sym) ? sym.name : undefined);
};

export const useAddNode = () => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const placement = Placement.useRegistry();

  return <V extends Node.Variant>({
    key: nodeKey,
    position,
    config: input,
    name,
    parent,
  }: AddNodeProps<V>) => {
    const config: Node.Config = Node.createConfig(input);
    const node = {
      key: nodeKey,
      name: name ?? defaultName(client, config) ?? "",
      config,
      parent,
    };
    const land = position == null ? placement?.get(key) : undefined;
    if (land != null) return land(node);
    dispatch(place({ ...node, position: position ?? xy.ZERO }));
  };
};

/** SymbolChange changes one symbol to the symbol that the input names. */
export interface SymbolChange<V extends Node.Variant = Node.Variant> {
  key: string;
  input: Node.Input<V>;
  /** The spec of the new symbol, which a custom symbol needs. */
  spec?: schematic.symbol.Spec;
}

const specOf = ({ input, spec }: SymbolChange): schematic.symbol.Spec | undefined => {
  if (spec != null || input.variant !== "symbol") return spec;
  const ref = (input as Node.Input<"symbol">).spec;
  return ref.type === "builtin" ? Node.BUILTINS.get(ref.name) : undefined;
};

/**
 * useChangeSymbol returns a callback that changes each symbol to the symbol its input
 * names, dispatched as a single undoable step. A name that is still the default of the
 * old symbol takes the default of the new symbol. A symbol node drops the bindings that
 * its new symbol orphans. Each node keeps the channels in its slots, as
 * {@link Node.changeConfig} moves them.
 * @throws {Error} if an input names a symbol node whose spec is not known.
 */
export const useChangeSymbol = () => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  return (changes: readonly SymbolChange[]) => {
    const s = client?.schematics.watch({ key }).getCached();
    if (client == null || !query.isLive(s)) return;
    const actions = changes.flatMap((change) => {
      const node = s.nodes.find((n) => n.key === change.key);
      if (node == null) throw new Error(`Element ${change.key} is not a symbol`);
      const { config } = node;
      const spec = specOf(change);
      if (change.input.variant === "symbol" && spec == null)
        throw new Error(`No spec to change ${change.key} to a symbol node`);
      const next: Node.Config = Node.changeConfig(config, change.input, spec);
      if (Node.symbolKey(next) === Node.symbolKey(config)) return [];
      const from = defaultName(client, config);
      const name = Node.followName(node.name, from, defaultName(client, next));
      // Text that a person wrote does not move inside a bubble on its own.
      if (Node.isLabeled(next) && Node.labelSide(next) === "center") {
        const reads =
          "label" in config && config.label.text === "" && node.name === from;
        const wasInside = Node.isLabeled(config) && Node.labelSide(config) === "center";
        if (!reads && !wasInside) next.places = Node.moveLabel(next, "top");
      }
      const changed = schematic.setChanged({ key: change.key, base: config, next });
      return name === node.name
        ? changed
        : [...changed, renameElement("nodes", change.key, name)];
    });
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

const drawnOf = (node: InternalNode | undefined): Mirror.Drawn => ({
  box: Diagram.internalNodeBox(node ?? null),
  ports:
    node == null
      ? []
      : Diagram.portsOf(node.internals).map(({ param, position }) => ({
          key: param,
          at: position,
        })),
});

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

/**
 * useStraighten returns a callback that straightens the lines in the given selection
 * and the lines joined to its symbols, dispatched as one undoable step. It returns
 * whether a line changed. Render it inside the schematic, where it reads the lines and
 * the ports as they draw.
 */
export const useStraighten = (): ((keys: readonly string[]) => boolean) => {
  const key = Scope.use();
  const client = Synnax.use();
  const dispatch = useSingleDispatch();
  const { nodesStore } = useReactFlowStoreApi();
  const lines = Edge.Lines.useStore("Schematic.useStraighten");
  return (keys) => {
    const s = client?.schematics.watch({ key }).getCached();
    if (!query.isLive(s)) return false;
    const { nodeLookup } = nodesStore.getState();
    const actions = Straighten.actions({
      doc: s,
      keys,
      endpointOf: ({ node, param }) => {
        const internal = nodeLookup.get(node);
        return internal == null
          ? null
          : Diagram.resolveEndpoint(internal.internals, param);
      },
      lines: lines.get(),
      bodies: lines.bodies(),
    });
    if (actions.length === 0) return false;
    dispatch(actions);
    return true;
  };
};
