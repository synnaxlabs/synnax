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
import { Store } from "@synnaxlabs/lyra/store";
import { deep, xy } from "@synnaxlabs/x";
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

const Lines = Store.createEntries<ReadonlyMap<string, Held>>(
  "Handle.Lines",
  deep.equal,
);

/** OccupiedProvider tells each handle which line holds it. */
export const OccupiedProvider = Lines.Context;

/** useHeld returns the line that holds each handle of the node, by handle key. It keeps
 * its identity until one of those lines changes. */
export const useHeld = (node: string | null): ReadonlyMap<string, Held> =>
  Lines.useEntry(node ?? "") ?? NONE;

/** tubesOf returns the outer width of the pipe on each handle that a pipe holds. */
const tubesOf = (held: ReadonlyMap<string, Held>): ReadonlyMap<string, number> => {
  const tubes = new Map<string, number>();
  held.forEach(({ tube }, key) => {
    if (tube != null) tubes.set(key, tube.width);
  });
  return tubes;
};

/** useTubes returns the outer width of the pipe on each handle of the node. */
export const useTubes = (node: string): ReadonlyMap<string, number> =>
  tubesOf(useHeld(node));

/** useAllTubes returns a function that returns the outer width of the pipe on each
 * handle of a node. */
export const useAllTubes = (): ((node: string) => ReadonlyMap<string, number>) => {
  const lines = Lines.useEntries();
  return (node) => tubesOf(lines.get(node) ?? NONE);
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

/** useOccupied returns the handles of the node whose port a line holds: each handle
 * that a line holds, and each other handle at its point. */
export const useOccupied = (node: string): ReadonlySet<string> => {
  const held = useHeld(node);
  const handleBounds = useNodesStore(
    (s) => s.nodeLookup.get(node)?.internals.handleBounds,
  );
  const ports = Diagram.portsOf({ positionAbsolute: xy.ZERO, handleBounds });
  return new Set([...held.keys()].flatMap((key) => port.keysAt(ports, key)));
};

/** OccupiedContext hands useOccupied of a node to each of its handles. */
export const [OccupiedContext, useOccupiedContext] = context.create<
  ReadonlySet<string>
>({ defaultValue: new Set(), displayName: "Handle.OccupiedContext" });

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
