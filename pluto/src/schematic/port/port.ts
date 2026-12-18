// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { xy } from "@synnaxlabs/x";

import type { Diagram } from "@/vis/diagram";

/** Pipe is what free reads of a pipe: its key and the handles it joins. */
export type Pipe = Pick<schematic.Edge, "key" | "source" | "target">;

/** EPS is how far apart, in diagram units, two handles may meet pipes and still be one
 * port. */
const EPS = 0.01;

const ENDS = ["source", "target"] as const;

/** samePoint reports whether two handles on one node share a port. */
export const samePoint = (a: xy.XY, b: xy.XY): boolean => xy.equals(a, b, EPS);

/**
 * keysAt returns the keys of the handles in ports that meet pipes at the point of the
 * handle param, param included. They are one port. ports are the handles of one node.
 */
export const keysAt = (ports: Diagram.Port[], param: string): string[] => {
  const at = ports.find((p) => p.param === param)?.position;
  if (at == null) return [param];
  return ports.filter((p) => samePoint(p.position, at)).map((p) => p.param);
};

/**
 * endsAt returns each pipe with an end at the port of handle, and which end. ports are
 * the handles of the node of handle.
 */
export const endsAt = <P extends Pipe>(
  pipes: P[],
  handle: schematic.Handle,
  ports: Diagram.Port[],
): { pipe: P; end: (typeof ENDS)[number] }[] => {
  const keys = keysAt(ports, handle.param);
  return pipes.flatMap((pipe) => {
    const end = ENDS.find(
      (e) => pipe[e].node === handle.node && keys.includes(pipe[e].param),
    );
    return end == null ? [] : [{ pipe, end }];
  });
};

/** unoccupied reports whether no pipe other than the one being dragged holds a port. */
export const unoccupied = (ends: { pipe: Pipe }[], moving?: string): boolean =>
  ends.every(({ pipe }) => pipe.key === moving);

/**
 * free returns true when a pipe from the symbol source may end on handle. ports are the
 * handles of the node of handle. A pipe never joins a symbol to itself, and a port
 * holds one pipe. The ends of moving, a pipe whose end a person drags, count as free.
 */
export const free = (
  pipes: Pipe[],
  source: string,
  handle: schematic.Handle,
  ports: Diagram.Port[],
  moving?: string,
): boolean =>
  handle.node !== source && unoccupied(endsAt(pipes, handle, ports), moving);
