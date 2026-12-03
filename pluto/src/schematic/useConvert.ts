// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { query } from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import { useReactFlowStoreApi } from "@xyflow/react";
import { useEffect } from "react";

import { Edge } from "@/schematic/edge";
import { Scope } from "@/schematic/scope";
import { tee } from "@/schematic/tee";
import { Synnax } from "@/synnax";
import { Diagram as Base } from "@/vis/diagram";

/**
 * useConvert puts a tee at each connection point of the schematic that more than one
 * line shares. It converts once, after every symbol has measured its handles and every
 * line that can draw has drawn, in one dispatch that undo does not take back. Call it
 * only for a person who can edit the schematic.
 */
export const useConvert = (): void => {
  const key = Scope.use();
  const client = Synnax.use();
  const lines = Edge.Lines.useStore("Schematic.useConvert");
  const { nodesStore } = useReactFlowStoreApi();
  const handleError = Status.useErrorHandler();
  useEffect(() => {
    if (client == null) return;
    /** attempt returns false while the symbols or the lines are not ready. */
    const attempt = (): boolean => {
      const s = client.schematics.watch({ key }).getCached();
      if (!query.isLive(s)) return false;
      const { nodeLookup } = nodesStore.getState();
      const portsOf = (node: string): tee.Port[] => {
        const internals = nodeLookup.get(node)?.internals;
        if (internals?.handleBounds == null) return [];
        const { source, target } = internals.handleBounds;
        return [...(source ?? []), ...(target ?? [])].flatMap((h) => {
          const param = h.id ?? "";
          const end = Base.resolveEndpoint(internals, param);
          return end == null ? [] : [{ param, ...end }];
        });
      };
      if (s.nodes.some((n) => nodeLookup.get(n.key)?.internals.handleBounds == null))
        return false;
      // A line that can draw lays out a frame after the symbols it joins. A line with
      // no path never draws, and the conversion leaves it out.
      const draws = (h: { node: string; param: string }): boolean =>
        portsOf(h.node).some((p) => p.param === h.param);
      if (
        s.edges.some(
          (e) =>
            draws(e.source) &&
            draws(e.target) &&
            lines.line(e.key) == null &&
            !lines.unrouted(e.key),
        )
      )
        return false;
      const actions = tee.convert({
        nodes: s.nodes,
        edges: s.edges,
        portsOf,
        pathOf: (edge) => lines.line(edge)?.points,
      });
      if (actions.length > 0)
        handleError(async () => {
          await client.schematics.dispatch(key, actions, { unrecorded: true });
        }, "Failed to put tees at shared connection points");
      return true;
    };
    if (attempt()) return;
    // The symbol that measures last can change no line. The lines commit after each
    // change to the symbols, with paths laid out for them, so the check runs there.
    const unsubscribe = lines.subscribeCommit(() => {
      if (attempt()) unsubscribe();
    });
    return unsubscribe;
  }, [client, key, lines, nodesStore, handleError]);
};
