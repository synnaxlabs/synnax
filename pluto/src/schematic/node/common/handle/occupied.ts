// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { xy } from "@synnaxlabs/x";
import { useNodesStore } from "@xyflow/react";

import { port } from "@/schematic/port";
import type { Tube } from "@/schematic/tube";
import { Diagram } from "@/vis/diagram";

/** Held is the line that holds a handle. */
export interface Held {
  key: string;
  /** tube is the line's tube, absent for a line with no tube, such as a wire. */
  tube?: Tube.Tube;
}

/** HeldLine is a line and the handles at its two ends. */
export interface HeldLine extends Pick<schematic.Edge, "key" | "source" | "target"> {
  tube?: Tube.Tube;
}

/** Occupied holds, by node key and then handle key, the line that holds each handle. */
type Occupied = ReadonlyMap<string, ReadonlyMap<string, Held>>;

const NONE: ReadonlyMap<string, Held> = new Map();

const [Context, useContext] = context.create<Occupied>({
  defaultValue: new Map(),
  displayName: "Handle.Context",
});

/** OccupiedProvider tells each handle which line holds it. */
export const OccupiedProvider = Context;

export const useTubes = (): ((node: string) => ReadonlyMap<string, number>) => {
  const occupied = useContext();
  return (node: string): ReadonlyMap<string, number> => {
    const tubes = new Map<string, number>();
    occupied.get(node)?.forEach(({ tube }, key) => {
      if (tube != null) tubes.set(key, tube.width);
    });
    return tubes;
  };
};

const widthOf = (held: Held | undefined): number => held?.tube?.width ?? 0;

/**
 * occupiedOf returns the line that holds each handle. Where several lines hold one
 * handle, it keeps the widest.
 */
export const occupiedOf = (lines: HeldLine[]): Occupied => {
  const out = new Map<string, Map<string, Held>>();
  for (const { key, source, target, tube } of lines)
    for (const { node, param } of [source, target]) {
      let handles = out.get(node);
      if (handles == null) {
        handles = new Map();
        out.set(node, handles);
      }
      const held: Held = tube == null ? { key } : { key, tube };
      if (!handles.has(param) || widthOf(held) > widthOf(handles.get(param)))
        handles.set(param, held);
    }
  return out;
};

/** useOccupied returns true when a line holds the port of the node's handle param: that
 * handle, or another handle of the node at its point. */
export const useOccupied = (node: string | null, param: string): boolean => {
  const occupied = useContext();
  const handleBounds = useNodesStore((s) =>
    node == null ? undefined : s.nodeLookup.get(node)?.internals.handleBounds,
  );
  const held = node == null ? undefined : occupied.get(node);
  if (held == null) return false;
  const ports = Diagram.portsOf({ positionAbsolute: xy.ZERO, handleBounds });
  return port.keysAt(ports, param).some((key) => held.has(key));
};

/** useHeld returns the line that holds each handle of the node, by handle key. */
export const useHeld = (node: string | null): ReadonlyMap<string, Held> => {
  const occupied = useContext();
  return (node == null ? undefined : occupied.get(node)) ?? NONE;
};

const [EndsContext, useEndsContext] = context.create<schematic.Ends | undefined>({
  defaultValue: undefined,
  displayName: "Handle.EndsContext",
});

/** EndsProvider tells each part how pipes join it when it sets no ends of its own. */
export const EndsProvider = EndsContext;

/** useEnds returns how pipes join a part whose own setting is own: own when set, else
 * the schematic's, else plain. */
export const useEnds = (own: schematic.Ends | undefined): schematic.Ends => {
  const fallback = useEndsContext();
  return own ?? fallback ?? "plain";
};
