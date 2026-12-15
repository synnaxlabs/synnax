// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type location, xy } from "@synnaxlabs/x";
import type { InternalNode } from "@xyflow/react";

import { Edge } from "@/schematic/edge";
import type { ElementConfig } from "@/schematic/element";
import { Node } from "@/schematic/node";
import { port } from "@/schematic/port";
import { Diagram as Base } from "@/vis/diagram";

/** PULL is how near, in screen pixels, a nozzle forms to the middle of a side before it
 * snaps there, and how near a handle that gives way to the nozzle holds the pipe. */
const PULL = 8;

/** REACH is how far, in screen pixels, a pipe end finds the wall of a tank. */
const REACH = 20;

/** halfOf returns half the width that a pipe draws at. */
export const halfOf = (e: schematic.Edge): number =>
  Edge.resolveSpec(e.config.variant).renderedWidth(e.config.strokeWidth) / 2;

/** Pulled is the end of a pipe that a person drags onto a wall. */
export interface Pulled {
  /** pipe is the key of the pipe. The handles it holds count as free. */
  pipe: string;
  /** handle is the handle that the dragged end leaves. */
  handle: schematic.Handle;
}

export interface NearestWallParams {
  nodes: Iterable<InternalNode>;
  configs: ReadonlyMap<string, ElementConfig>;
  edges: schematic.Edge[];
  /** source is the symbol the pipe leaves. It never joins its own wall. */
  source: string;
  /** cursor is the point that looks for a wall, in diagram units. */
  cursor: xy.XY;
  /** zoom turns screen pixels into diagram units. */
  zoom: number;
  /** snap snaps a new nozzle to the grid along its wall while it is on. */
  snap?: Base.snap.State;
  /** half is half the width of the pipe that joins. */
  half: number;
  /** side keeps only the wall on that side of each tank. */
  side?: location.Outer;
  /** pulled is the end of a pipe that a person drags, if they drag one. */
  pulled?: Pulled;
}

/** Wall is where a pipe end joins the wall of a tank. */
export interface Wall {
  /** tank is the key of the tank's node. */
  tank: string;
  config: schematic.TankNodeConfig;
  /** spot is the nozzle that forms on the wall. */
  spot: Node.Tank.Spot;
  /** at is where the nozzle forms, in diagram units. */
  at: xy.XY;
  /** d is how far the cursor lies from at, in diagram units. */
  d: number;
  /** handle is the handle of the tank that holds the pipe in place of the nozzle, and
   * whether it is free, or null when the nozzle forms. */
  handle: { port: Base.Port; free: boolean } | null;
}

/**
 * nearestWall returns where a pipe end at the cursor joins the nearest wall of a tank,
 * or null away from every wall. A handle near the spot holds the pipe in place of a
 * new nozzle. A handle that goes away once the nozzle forms, a default point with no
 * pipe or a nozzle the pulled end leaves, holds it only where it sits. Any other keeps
 * the new nozzle clear of the fillets of the pipe that holds it.
 */
export const nearestWall = ({
  nodes,
  configs,
  edges,
  source,
  cursor,
  zoom,
  snap,
  half,
  side,
  pulled,
}: NearestWallParams): Wall | null => {
  const pull = PULL / zoom;
  const grid = snap?.disabled === false ? Base.snap.GRID : undefined;
  let nearest = Infinity;
  let found: (Omit<Wall, "handle"> & { node: InternalNode }) | null = null;
  for (const node of nodes) {
    const config = configs.get(node.id);
    if (config?.variant !== "tank" || node.id === source) continue;
    // The node's border holds the tank, so its wall sits inside the border.
    const { width: inner } = config.dimensions;
    const border = Math.max(0, ((node.measured.width ?? inner) - inner) / 2);
    const origin = xy.translate(node.internals.positionAbsolute, border);
    const spot = Node.Tank.spot({
      outline: config,
      cursor: xy.sub(cursor, origin),
      origin,
      grid,
      pull,
      reach: REACH / zoom,
      half,
    });
    if (spot == null || (side != null && spot.nozzle.edge !== side)) continue;
    const at = xy.translate(origin, spot.point);
    const d = xy.distance(at, cursor);
    if (d >= nearest) continue;
    nearest = d;
    found = { node, tank: node.id, config, spot, at, d };
  }
  if (found == null) return null;
  const { node, ...wall } = found;
  const stored = wall.config.nozzles ?? {};
  let best: { port: Base.Port; free: boolean; d: number } | null = null;
  const ports = Base.portsOf(node.internals);
  for (const p of ports) {
    const handle = { node: node.id, param: p.param };
    const free = port.free(edges, source, handle, ports, pulled?.pipe);
    const left = pulled?.handle.node === node.id && pulled.handle.param === p.param;
    const goes =
      free &&
      (Object.keys(stored).length === 0 || (left && stored[p.param]?.blind !== true));
    // A new nozzle keeps clear of the fillets of the pipe that holds the handle.
    const holder = edges.find(
      (e) =>
        (e.source.node === node.id && e.source.param === p.param) ||
        (e.target.node === node.id && e.target.param === p.param),
    );
    const held = holder == null ? half : halfOf(holder);
    const radius = goes ? pull : Node.Tank.clearance(half, held);
    const d = xy.distance(p.position, wall.at);
    if (d <= radius && (best == null || d < best.d)) best = { port: p, free, d };
  }
  return {
    ...wall,
    handle: best == null ? null : { port: best.port, free: best.free },
  };
};
