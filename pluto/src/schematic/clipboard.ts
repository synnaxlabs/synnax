// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  color,
  DisconnectedError,
  query,
  schematic,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { type dimensions, type record, uuid, xy } from "@synnaxlabs/x";
import type { RefObject } from "react";

import { Group } from "@/schematic/group";
import { useSingleDispatch } from "@/schematic/queries";
import { useKey } from "@/schematic/Suspended";
import { Synnax } from "@/synnax";
import { Diagram } from "@/vis/diagram";

// The "web " prefix is required: Chrome silently drops custom MIME types from
// the clipboard without it.
const MIME = "web application/synnax-schematic+json";

const namedKey = (value: unknown): color.Key | null => {
  const ref = color.namedRefZ.safeParse(value);
  return ref.success ? ref.data.key : null;
};

/**
 * @returns a function that drops each named color the Core does not hold from a config,
 * such as one copied from another Core. A symbol paints its fallback in its place.
 */
const dropMissingColors = async (
  client: Client,
  configs: record.Unknown[],
): Promise<(config: record.Unknown) => record.Unknown> => {
  const keys = configs.flatMap((c) =>
    Object.values(c).flatMap((v) => namedKey(v) ?? []),
  );
  if (keys.length === 0) return (config) => config;
  const held = new Set(
    (await client.colors.retrieve({ where: { key: { in: keys } } })).map((n) => n.key),
  );
  return (config) =>
    Object.fromEntries(
      Object.entries(config).filter(([, v]) => {
        const key = namedKey(v);
        return key == null || held.has(key);
      }),
    );
};

export interface UseClipboardParams {
  selected?: string[];
  onCut?: (remaining: string[]) => void;
  onPaste?: (newKeys: string[]) => void;
  container?: RefObject<HTMLDivElement | null>;
  /**
   * sizeOf returns the size a node draws at, or null before it has one. A pasted node
   * takes the size of the node it copies, so it joins the container whose wall holds
   * its center. A node with no size, as after a cut or from another schematic, joins
   * the container that holds its top left, as a drop does.
   */
  sizeOf?: (node: string) => dimensions.Dimensions | null;
}

export const useClipboard = ({
  selected,
  onCut,
  onPaste,
  container,
  sizeOf,
}: UseClipboardParams): Diagram.UseClipboardReturn => {
  const key = useKey();
  const dispatch = useSingleDispatch();
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  // Nodes and edges carry their own configs, so the clipboard holds no others.
  const adapter: Diagram.ClipboardAdapter<schematic.Node, schematic.Edge, never> = {
    mime: MIME,
    edgeKey: (edge) => edge.key,
    getSnapshot: () => {
      const cached = client?.schematics.watch(key).getCached();
      if (!query.isLive(cached)) return null;
      const { nodes, edges } = cached;
      return { nodes, edges, configs: {} };
    },
    apply: ({ nodes, edges, remap, offset }) =>
      handleError(async () => {
        if (client == null)
          throw new DisconnectedError("Cannot paste: no Core connected.");
        const drop = await dropMissingColors(client, [
          ...nodes.map(({ node }) => node.config),
          ...edges.map(({ edge }) => edge.config),
        ]);
        const actions: schematic.Action[] = [];
        const cached = client.schematics.watch(key).getCached();
        const live = query.isLive(cached) ? cached.nodes : [];
        const copied = new Map(Object.entries(remap).map(([from, to]) => [to, from]));
        // A pasted node keeps its group only when the group was pasted with it, and
        // never its lock. Else it joins the container whose wall holds its center.
        const containerOf = ({ key, position }: schematic.Node): string | undefined => {
          const size = sizeOf?.(copied.get(key) ?? key);
          const at =
            size == null
              ? position
              : { x: position.x + size.width / 2, y: position.y + size.height / 2 };
          return Group.containerAt(live, at) ?? undefined;
        };
        for (const { node } of nodes) {
          const { parent, ...rest } = node;
          const pastedParent =
            (parent == null ? undefined : remap[parent]) ?? containerOf(node);
          const config = schematic.nodeConfigZ.parse(drop(rest.config));
          const pasted = { ...rest, config, locked: false };
          actions.push(
            schematic.setNode({
              node: pastedParent == null ? pasted : { ...pasted, parent: pastedParent },
            }),
          );
        }
        const edgeKeys: string[] = [];
        for (const { edge } of edges) {
          const parsed = schematic.edgeConfigZ.parse(drop(edge.config));
          const config = {
            ...parsed,
            bends: parsed.bends.map((b) => xy.translate(b, offset)),
          };
          const edgeKey = uuid.create();
          edgeKeys.push(edgeKey);
          actions.push(schematic.addEdge({ edge: { ...edge, config, key: edgeKey } }));
        }
        dispatch(actions);
        if (actions.length > 0) onPaste?.([...Object.values(remap), ...edgeKeys]);
      }, "Failed to paste"),
    // A cut copies what a lock holds in place but leaves it on the schematic.
    remove: ({ nodes, edges }) => {
      const cached = client?.schematics.watch(key).getCached();
      const pinned = query.isLive(cached)
        ? Group.pinnedOf(cached.nodes, cached.edges)
        : new Set<string>();
      const free = (k: string): boolean => !pinned.has(k);
      dispatch([
        ...nodes.filter(free).map((key) => schematic.removeNode({ key })),
        ...edges.filter(free).map((key) => schematic.removeEdge({ key })),
      ]);
    },
  };
  return Diagram.useClipboard({ adapter, selected, onCut, container });
};
