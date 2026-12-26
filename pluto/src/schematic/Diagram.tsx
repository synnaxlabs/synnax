// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { Component } from "@synnaxlabs/lyra/component";
import { context } from "@synnaxlabs/lyra/context";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Theming } from "@synnaxlabs/lyra/theming";
import { array, box, deep, xy } from "@synnaxlabs/x";
import {
  EdgeLabelRenderer,
  type InternalNode,
  useNodesStore,
  useReactFlowStoreApi,
} from "@xyflow/react";
import {
  type PropsWithChildren,
  type ReactElement,
  type RefObject,
  useEffect,
  useLayoutEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";

import { CSS } from "@/css";
import { type Body, usePlacement } from "@/schematic/control/usePlacement";
import { DragScope } from "@/schematic/DragScope";
import { Edge } from "@/schematic/edge";
import { type ElementConfig, renameElement } from "@/schematic/element";
import { Group } from "@/schematic/group";
import { useOccupiedPorts } from "@/schematic/held";
import {
  createHighlightStore,
  HighlightContext,
  useHighlighted,
} from "@/schematic/highlight";
import { Keepout } from "@/schematic/keepout";
import { Lens } from "@/schematic/lens";
import { useLock } from "@/schematic/lock";
import { Node } from "@/schematic/node";
import {
  useAllEdges,
  useAllNodes,
  useConfigs,
  useElementConfig,
  useElementName,
  useEnds,
  useLocked,
  useParentOf,
  useSingleDispatch,
} from "@/schematic/queries";
import { rect } from "@/schematic/rect";
import { Reported } from "@/schematic/reported";
import { Scene } from "@/schematic/scene";
import { useKey } from "@/schematic/Suspended";
import { usePen } from "@/schematic/usePen";
import { useSplice } from "@/schematic/useSplice";
import { Diagram as Base } from "@/vis/diagram";

// The partial merges against the latest config through a ref, not the render's
// closure, so two changes in one tick both land.
const useConfig = <T extends ElementConfig>(
  key: string,
): [T | undefined, (config: Partial<T>) => void] => {
  const config = useElementConfig({ elKey: key });
  const configRef = useSyncedRef(config);
  const dispatch = useSingleDispatch();
  const handleChange = (partial: Partial<T>) => {
    const current = configRef.current;
    if (current == null) return;
    dispatch(
      schematic.setChanged({ key, base: current, next: { ...current, ...partial } }),
    );
  };
  return [config as T | undefined, handleChange];
};

const useNameProps = (
  field: schematic.ElementField,
  key: string,
): { name: string; onNameChange: (name: string) => void } => {
  const name = useElementName({ elKey: key });
  const dispatch = useSingleDispatch();
  const onNameChange = (next: string) => dispatch(renameElement(field, key, next));
  return { name, onNameChange };
};

const [LockedContext, useLockedContext] = context.create<ReadonlySet<string>>({
  defaultValue: new Set(),
  displayName: "Schematic.LockedContext",
});

// handlesKeyOf names what places a node's handles: its symbol, its turn, and its flip.
const handlesKeyOf = (config: Node.Config | undefined): string | null => {
  if (config == null) return null;
  const orientation = "orientation" in config ? config.orientation : "";
  const mirrored = "mirrored" in config && config.mirrored;
  return `${Node.symbolKey(config)}:${orientation}:${mirrored}`;
};

const [ParentOfContext, useParentOfContext] = context.create<Map<string, string>>({
  defaultValue: new Map(),
  displayName: "Schematic.ParentOfContext",
});

// The group that a person is inside, after a double-click on one of its members.
const [FocusContext, useFocusContext] = context.create<string | null>({
  defaultValue: null,
  displayName: "Schematic.FocusContext",
});

export { FocusContext };

// How drags snap, so the pen snaps a nozzle on a tank's wall as they do.
const [SnapContext, useSnapContext] = context.create<Base.snap.State | undefined>({
  defaultValue: undefined,
  displayName: "Schematic.SnapContext",
});

export { SnapContext };

// Whether several items are selected. No item then shows its edit controls, until a
// click keeps one item.
const [MultiContext, useMultiContext] = context.create<boolean>({
  defaultValue: false,
  displayName: "Schematic.MultiContext",
});

export { MultiContext };

// Whether one of the groups is selected. A selected item that a selected group holds
// leaves its outline and edit controls to the group.
const useAnySelected = (groups: readonly string[], selected: boolean): boolean =>
  useNodesStore(
    (s) => selected && groups.some((g) => s.nodeLookup.get(g)?.selected === true),
  );

const NodeRenderer = ({
  position,
  nodeKey,
  selected,
  draggable,
}: Base.NodeProps): ReactElement | null => {
  const [config, handleChange] = useConfig<Node.Config>(nodeKey);
  const nameProps = useNameProps("nodes", nodeKey);
  const locked = useLockedContext().has(nodeKey);
  const parent = useParentOfContext().get(nodeKey);
  const covered = useAnySelected(parent == null ? [] : [parent], selected);
  const focused = useFocusContext() === nodeKey;
  const highlighted = useHighlighted(nodeKey);
  const faded = Lens.useFaded(nodeKey);
  const hover = Lens.useHover();
  const lock = useLock();
  const handleLockChange = (next: boolean) => lock.set([nodeKey], next);
  const multi = useMultiContext() && selected;
  Node.Handle.useRefresh(nodeKey, handlesKeyOf(config));
  // React flow takes time to unmount, so the config can be temporarily undefined.
  if (config == null) return null;
  let content: ReactElement;
  if (Node.isJunction(config))
    content = (
      <>
        <Node.Junction config={config} />
        <Tee nodeKey={nodeKey} />
      </>
    );
  else {
    // Most symbols take no position, so a move draws them again only when they do.
    const Spec = Node.resolveSpec(config.variant);
    content = (
      <Spec.Node
        {...nameProps}
        config={config}
        onConfigChange={handleChange}
        position={Spec.needsPosition === true ? position : undefined}
        nodeKey={nodeKey}
        selected={selected && !covered}
        draggable={draggable}
        locked={locked}
        onLockChange={handleLockChange}
      />
    );
  }
  // The marks style the node of React Flow around this element, which shows nothing.
  return (
    <div
      className={CSS.cls(
        CSS.BE("schematic", "node"),
        covered && CSS.BEM("schematic", "node", "covered"),
        focused && CSS.BEM("schematic", "node", "focused"),
        highlighted && CSS.BEM("schematic", "node", "highlighted"),
        faded && CSS.BEM("schematic", "node", "faded"),
      )}
      onPointerEnter={() => hover(nodeKey)}
      onPointerLeave={() => hover(null)}
    >
      <Node.Grid.ControlsContext value={!multi}>{content}</Node.Grid.ControlsContext>
    </div>
  );
};

/** TeePen is how a tee shows while a person draws or pulls a line. Every tee shows, the
 * tee the line will end on is forming, and a tee that goes away on release heals. */
type TeePen = "shown" | "forming" | "heals";

const teePenOf = (draft: Edge.Lines.Draft | null, key: string): TeePen | null => {
  if (draft == null) return null;
  if (draft.heals === key) return "heals";
  return draft.target?.node === key ? "forming" : "shown";
};

/**
 * Tee is the grip of a junction, drawn where its lines meet. A drag on it moves the
 * junction, and a click selects it. A hover on it marks the lines that follow it.
 */
const Tee = ({ nodeKey }: { nodeKey: string }): ReactElement => {
  const meet = Edge.Lines.useMeet(nodeKey) ?? xy.ZERO;
  const lines = Edge.Lines.useStore("Schematic.Tee");
  const pen = useSyncExternalStore(lines.subscribeInput, () =>
    teePenOf(lines.draft(), nodeKey),
  );
  // A tee that goes away under the pointer gets no pointer leave, so the tee holds the
  // hot key only while it is both hovered and mounted.
  const [hovered, setHovered] = useState(false);
  useEffect(() => {
    if (!hovered) return;
    lines.setHot(nodeKey);
    return () => lines.setHot(null);
  }, [hovered, lines, nodeKey]);
  return (
    <div
      className={CSS.cls(
        CSS.B("tee"),
        Base.LIVE_ZOOM_CLASS,
        Node.Grid.DRAG_HANDLE_CLASS,
        pen != null && CSS.BM("tee", pen),
      )}
      style={{ left: `calc(50% + ${meet.x}px)`, top: `calc(50% + ${meet.y}px)` }}
      onPointerEnter={() => setHovered(true)}
      onPointerLeave={() => setHovered(false)}
    />
  );
};

/** FormingTees draws a filled tee grip where each new tee forms when the person lets
 * go of the line they draw. */
const FormingTees = (): ReactElement | null => {
  const lines = Edge.Lines.useStore("Schematic.FormingTees");
  const tees = useSyncExternalStore(lines.subscribeInput, () => lines.draft()?.tees);
  if (tees == null || tees.length === 0) return null;
  return (
    <EdgeLabelRenderer>
      {tees.map((at, i) => (
        <div
          key={i}
          className={CSS.cls(
            CSS.B("tee"),
            Base.LIVE_ZOOM_CLASS,
            CSS.BM("tee", "forming"),
          )}
          style={{ left: at.x, top: at.y }}
        />
      ))}
    </EdgeLabelRenderer>
  );
};

const EdgeRenderer = (props: Base.EdgeProps): ReactElement | null => {
  const { edgeKey, sourceNode, targetNode, selected } = props;
  const [config, handleChange] = useConfig(edgeKey);
  const nameProps = useNameProps("edges", edgeKey);
  const holders = Group.holdersOf(
    { key: edgeKey, source: { node: sourceNode }, target: { node: targetNode } },
    useParentOfContext(),
  );
  // A line that a selected group holds keeps its selected stroke, but no grips.
  const covered = useAnySelected(holders, selected);
  const highlighted = useHighlighted(edgeKey);
  const multi = useMultiContext();
  // React flow takes time to unmount, so the config can be temporarily undefined.
  if (config == null) return null;
  const Spec = Edge.resolveSpec(config.variant);
  return (
    <Spec.Edge
      {...nameProps}
      config={config as Edge.Config}
      onChange={handleChange}
      {...props}
      selected={selected && !covered}
      grips={!multi}
      highlighted={highlighted}
    />
  );
};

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

/**
 * useControlPlacement keeps the control icons clear of what the diagram draws. An item
 * of edits changes only when a person edits the diagram.
 */
const useControlPlacement = (
  lines: Edge.Lines.Store,
  keepouts: Keepout.Store,
  configsRef: RefObject<ReadonlyMap<string, unknown>>,
  editsRef: RefObject<readonly unknown[]>,
): void => {
  const { nodesStore } = useReactFlowStoreApi();
  usePlacement({
    read: () => {
      const bodies: Body[] = [];
      for (const node of nodesStore.getState().nodeLookup.values()) {
        const config = configsRef.current.get(node.id) as Node.Config | undefined;
        if (config == null) continue;
        const origin = node.internals.positionAbsolute;
        const parts = keepouts.get().get(node.id) ?? [];
        bodies.push({
          key: node.id,
          origin,
          box: box.construct(xy.ZERO, box.dims(Base.internalNodeBox(node))),
          through: Node.routingOf(config) === "through",
          readout: keepouts.readouts().get(node.id),
          side: Node.iconSideOf(config),
          icon: keepouts.icons().get(node.id),
          texts: parts.filter((p) => !p.drawing).map((p) => p.box),
          drawing: parts.find((p) => p.drawing)?.box,
        });
      }
      const drawn = lines.get();
      return {
        bodies,
        drawing: [...editsRef.current, keepouts.refits()],
        lines: {
          texts: drawn.flatMap(({ labels }) => labels.map(Edge.Lines.areaOf)),
          shapes: drawn.flatMap(({ points, width }) => rect.ofLine(points, width)),
        },
      };
    },
    subscribe: (onChange) => {
      const unsubscribers = [
        lines.subscribeCommit(onChange),
        keepouts.subscribeItems(onChange),
      ];
      return () => unsubscribers.forEach((u) => u());
    },
  });
};

const LinesProvider = ({ children }: PropsWithChildren): ReactElement => {
  const key = useKey();
  const edges = useAllEdges({ key });
  const nodes = useAllNodes({ key });
  const configs = useConfigs({ key, keys: edges.map((e) => e.key) });
  const nodeConfigs = useConfigs({ key, keys: nodes.map((n) => n.key) });
  const ends = useEnds({ key });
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
  const snapRef = useSyncedRef(useSnapContext());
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

const Provider = ({ children }: PropsWithChildren): ReactElement => {
  const parentOf = useParentOf();
  const members = Group.childrenOf(parentOf);
  const locked = useLocked();
  const [highlight] = useState(createHighlightStore);
  return (
    <Node.GroupBox.MembersProvider value={members}>
      <ParentOfContext value={parentOf}>
        <LockedContext value={locked}>
          <HighlightContext value={highlight}>
            <DragScope>
              <LinesProvider>{children}</LinesProvider>
            </DragScope>
          </HighlightContext>
        </LockedContext>
      </ParentOfContext>
    </Node.GroupBox.MembersProvider>
  );
};

export const Diagram = Base.create({
  node: Component.renderProp(NodeRenderer),
  edge: Component.renderProp(EdgeRenderer),
  connectionLine: Component.renderProp(Edge.ConnectionLine),
  Provider,
});
