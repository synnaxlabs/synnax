// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Theming } from "@synnaxlabs/lyra/theming";
import { array, deep } from "@synnaxlabs/x";
import { type InternalNode, useReactFlowStoreApi } from "@xyflow/react";
import {
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
  useState,
} from "react";

import { Edge } from "@/schematic/edge";
import { useOccupiedPorts } from "@/schematic/held";
import { Keepout } from "@/schematic/keepout";
import { Node } from "@/schematic/node";
import { useAllEdges, useAllNodes, useConfigs, useEnds } from "@/schematic/queries";
import { Reported } from "@/schematic/reported";
import { Scene } from "@/schematic/scene";
import { FormingTees } from "@/schematic/TeeGrips";
import { useControlPlacement } from "@/schematic/useControlPlacement";
import { usePen } from "@/schematic/usePen";
import { useSplice } from "@/schematic/useSplice";
import type { Diagram } from "@/vis/diagram";

/** geometryOf lists what a move or a new size of any symbol changes. React Flow keeps
 * the bounds of a symbol's handles until it measures them again. */
const geometryOf = (nodes: ReadonlyMap<string, InternalNode>): unknown[] =>
  Array.from(nodes.values()).flatMap(({ internals, measured }) => [
    internals.positionAbsolute.x,
    internals.positionAbsolute.y,
    measured.width,
    measured.height,
    internals.handleBounds,
  ]);

/** FRAME_BUDGET is the search steps a pass in a frame of movement spends on lines that
 * only might get better, so a drag on a busy schematic keeps its frame rate. The rest
 * route in the first frame without movement. */
const FRAME_BUDGET = 4_000;

export interface LinesProviderProps extends PropsWithChildren {
  /** How drags snap. The pen snaps a nozzle on a tank's wall as they do. */
  snap: Diagram.snap.State;
}

/** LinesProvider lays out the lines of the schematic and draws them. It lays them out
 * again when an edit or a drag changes what they join or pass. */
export const LinesProvider = ({ snap, children }: LinesProviderProps): ReactElement => {
  const edges = useAllEdges();
  const nodes = useAllNodes();
  const configs = useConfigs({ keys: edges.map((e) => e.key) });
  const nodeConfigs = useConfigs({ keys: nodes.map((n) => n.key) });
  const ends = useEnds();
  const { nodesStore } = useReactFlowStoreApi();
  const [lines] = useState(Edge.Lines.createStore);
  const [keepouts] = useState(Keepout.createStore);
  const [traces] = useState(Reported.createStore<Node.GroupBox.Trace>);
  const [starts] = useState(Reported.createStore<Node.Handle.Starts>);
  const [cache] = useState(Edge.Route.createCache);
  const theme = Theming.use();
  const full = edges.flatMap((e): schematic.Edge[] => {
    const config = configs.get(e.key) as Edge.Config | undefined;
    return config == null ? [] : [{ ...e, config }];
  });
  const occupied = useOccupiedPorts(edges);
  const fullRef = useSyncedRef(full);
  const nodeConfigsRef = useSyncedRef(nodeConfigs);
  const snapRef = useSyncedRef(snap);
  usePen(lines, fullRef, nodeConfigsRef, snapRef);
  useSplice(lines, fullRef, nodeConfigsRef, snapRef);
  const editsRef = useSyncedRef([edges, configs, nodeConfigs]);
  useControlPlacement(lines, keepouts, nodeConfigsRef, editsRef);

  const lastRef = useRef<{ scene: Scene.Scene; layout: Edge.Lines.Layout } | null>(
    null,
  );
  /** layOut lays the lines out again, unless nothing they are laid out from changed. */
  const layOut = (moved: boolean): void => {
    const scene = Scene.create({
      nodes: nodesStore.getState().nodeLookup,
      edges: full,
      configs: nodeConfigs,
      ends,
      occupied,
      keepouts: keepouts.get(),
      traces: traces.get(),
      starts: starts.get(),
      theme,
      lines,
    });
    const last = lastRef.current;
    const budget = moved ? FRAME_BUDGET : undefined;
    const layout =
      last != null && !Edge.Route.owes(cache) && deep.equal(last.scene, scene)
        ? last.layout
        : Edge.Lines.layout({ ...scene, cache, budget });
    lastRef.current = { scene, layout };
    lines.commit(layout);
  };
  const layOutRef = useSyncedRef(layOut);
  const settleRef = useRef<(() => void) | null>(null);

  // One change can reach the document, React Flow, and the reports of the symbols in
  // turn, so all of them share one pass. A pan or a zoom moves no line, so a pass where
  // no symbol moved and nobody forced it lays out nothing, unless the router still owes
  // lines.
  useLayoutEffect(() => {
    let frame: number | null = null;
    let geometry: unknown[] = [];
    let forced = false;
    const cancel = (): void => {
      if (frame != null) cancelAnimationFrame(frame);
      frame = null;
    };
    const pass = (): void => {
      cancel();
      const next = geometryOf(nodesStore.getState().nodeLookup);
      const moved = forced || !array.equal(geometry, next);
      if (!moved && !Edge.Route.owes(cache)) return;
      geometry = next;
      forced = false;
      layOutRef.current(moved);
      if (Edge.Route.owes(cache)) schedule();
    };
    const schedule = (): void => {
      if (frame == null) frame = requestAnimationFrame(pass);
    };
    const force = (): void => {
      forced = true;
      schedule();
    };
    // React Flow takes the new symbols at the end of the commit that draws them. A pass
    // right after it reads them where they are, and still lands before the paint.
    settleRef.current = () => {
      force();
      queueMicrotask(() => {
        if (forced && frame != null) pass();
      });
    };
    const unsubscribers = [
      nodesStore.subscribe(schedule),
      keepouts.subscribe(force),
      traces.subscribe(force),
      starts.subscribe(force),
      lines.subscribeInput(force),
    ];
    return () => {
      settleRef.current = null;
      unsubscribers.forEach((u) => u());
      cancel();
    };
  }, [nodesStore, keepouts, traces, starts, lines, layOutRef, cache]);
  useLayoutEffect(
    () => settleRef.current?.(),
    [edges, configs, nodeConfigs, ends, theme],
  );

  return (
    <Keepout.Context value={keepouts}>
      <Node.GroupBox.TraceContext value={traces}>
        <Edge.Lines.Context value={lines}>
          <Node.Handle.OccupiedProvider value={occupied}>
            <Node.Handle.EndsProvider value={ends}>
              <Node.Handle.StartsProvider value={starts}>
                <Edge.Lines.Layer edges={full} />
                <FormingTees />
                {children}
              </Node.Handle.StartsProvider>
            </Node.Handle.EndsProvider>
          </Node.Handle.OccupiedProvider>
        </Edge.Lines.Context>
      </Node.GroupBox.TraceContext>
    </Keepout.Context>
  );
};
