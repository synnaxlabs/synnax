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
import { box, primitive, xy } from "@synnaxlabs/x";
import { EdgeLabelRenderer, useNodesStore, useReactFlowStoreApi } from "@xyflow/react";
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
  inheritedColor,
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
      {content}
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
      highlighted={highlighted}
    />
  );
};

/**
 * wallOf returns the wall of a container as lines see it, centered on the box of its
 * node, or undefined for any other node. A custom outline takes the trace of what it
 * draws.
 */
const wallOf = (
  config: Node.Config,
  at: box.Box,
  trace: Node.GroupBox.Trace | undefined,
): Edge.Lines.Wall | undefined => {
  if (config.variant !== Node.GroupBox.VARIANT || config.wall == null) return undefined;
  const { width, height } = config.wall.dimensions;
  const origin = xy.translate(box.center(at), { x: -width / 2, y: -height / 2 });
  return {
    kind: config.wall.kind,
    rings: Node.GroupBox.boundaryOf(config.wall, origin, trace),
  };
};

/** FRAME_BUDGET is the search steps a pass in a frame of movement spends on lines that
 * only might get better, so a drag on a busy schematic keeps its frame rate. The rest
 * route in the first frame without movement. */
const FRAME_BUDGET = 4_000;

/** DRAFT_TARGET is the key of the body at the free end of a line a person draws. */
const DRAFT_TARGET = "pluto-lines-draft-target";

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
  const [traces] = useState(Node.GroupBox.createTraceStore);
  const [starts] = useState(Node.Handle.createStarts);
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

  const recompute = (budget?: number): void => {
    const { nodeLookup } = nodesStore.getState();
    const reported = keepouts.get();
    const traced = traces.get();
    const started = starts.get();
    const draft = lines.draft();
    const bodies = new Map<string, Edge.Lines.Body>();
    for (const node of nodeLookup.values()) {
      const config = nodeConfigs.get(node.id) as Node.Config | undefined;
      if (config == null) continue;
      const at = node.internals.positionAbsolute;
      const nodeBox = Base.internalNodeBox(node);
      const junction = Node.isJunction(config);
      // Automatic tees and line ends are crosses with unused ports.
      const cross =
        junction &&
        config.spec.type === "builtin" &&
        config.spec.name === "cross_junction";
      bodies.set(node.id, {
        key: node.id,
        box: nodeBox,
        routing: Node.routingOf(config),
        keepouts: (reported.get(node.id) ?? []).map((k) => ({
          box: box.translate(k.box, at),
          drawing: k.drawing,
        })),
        fitting: junction ? Node.teeLookOf(config, ends) : undefined,
        arms:
          junction &&
          draft?.heals !== node.id &&
          (occupied.get(node.id)?.size ?? 0) < (cross ? 1 : 3)
            ? Base.portsOf(node.internals).map((p) => p.orientation)
            : undefined,
        wall: wallOf(config, nodeBox, traced.get(node.id)),
      });
    }
    // Corners of a path between two symbols that move together move with them.
    const stored = new Map(nodes.map((n) => [n.key, n.position]));
    const deltas = new Map<string, xy.XY>();
    for (const node of nodeLookup.values()) {
      const at = stored.get(node.id);
      if (at != null && !xy.equals(at, node.position))
        deltas.set(node.id, xy.sub(node.position, at));
    }
    const carried = new Map(Edge.Pen.carry(full, deltas).map((c) => [c.key, c.bends]));
    // A pipe draws the ends look of the symbol it meets at a handle. A line part takes
    // the pipe to its center and draws its own look, and a tee's look draws on its
    // arms. A symbol that draws its own ends takes none, as a plate exchanger flanges
    // its ports and an agitator draws the flange it stands on. Where the symbol draws
    // the faces of its flanges, a flanged pipe draws only its own ring. A tank draws
    // the neck of its nozzle and the flange on its face in its own color, and the pipe
    // and any other look begin at the face, which the tank reports. A jacketed pipe's
    // inner tube runs on into the tank, so it still draws from its handle.
    const fittingOf = (
      node: string,
      port: string,
      draw: Edge.Draw,
    ): Pick<Edge.Lines.End, "fitting" | "start" | "face" | "overlap"> => {
      const config = nodeConfigs.get(node) as Node.Config | undefined;
      if (config?.variant === "tank") {
        const start = started.get(node)?.get(port);
        const at = nodeLookup.get(node)?.internals.positionAbsolute;
        if (start == null || at == null) return {};
        const point = xy.translate(at, start);
        // A live level reaches the nozzle face. Only overlap enough to seal the seam.
        const live = primitive.isNonZero(config.channel) && !config.levelHidden;
        const face =
          draw === "jacketed" ? {} : { face: point, overlap: live ? 0.5 : undefined };
        const look = config.nozzles?.[port]?.ends ?? config.ends ?? ends;
        if (look == null || look === "plain" || look === "flanged") return face;
        return { ...face, fitting: look, start: point };
      }
      if (config?.variant !== "symbol" || bodies.get(node)?.routing !== "around")
        return {};
      if (!Node.takesEnds(config, port)) return {};
      const look = config.ends ?? ends;
      const { spec } = config;
      const faced = spec.type === "builtin" && Node.flangeFaced(spec.name);
      return { fitting: look === "flanged" && faced ? "mate" : look };
    };
    const pipes: Edge.Lines.Pipe[] = [];
    for (const edge of full) {
      const { config } = edge;
      const sourceNode = nodeLookup.get(edge.source.node);
      const targetNode = nodeLookup.get(edge.target.node);
      if (sourceNode == null || targetNode == null) continue;
      const source = Base.resolveEndpoint(sourceNode.internals, edge.source.param);
      const target = Base.resolveEndpoint(targetNode.internals, edge.target.param);
      if (source == null || target == null) continue;
      const spec = Edge.resolveSpec(config.variant);
      const { level, positions } = config.label;
      const text = Node.Label.drawnText(config.label, edge.name).trim();
      const size = theme.typography[level].size * theme.sizes.base;
      pipes.push({
        key: edge.key,
        source: {
          node: edge.source.node,
          handle: source,
          ...fittingOf(edge.source.node, edge.source.param, spec.draw),
        },
        target: {
          node: edge.target.node,
          handle: target,
          ...fittingOf(edge.target.node, edge.target.param, spec.draw),
        },
        variant: config.variant,
        bends: lines.dragged(edge.key) ?? carried.get(edge.key) ?? config.bends,
        replaced: edge.key === draft?.replaces,
        segments: config.segments,
        strokeWidth: config.strokeWidth,
        color: config.strokeColor,
        tubular: Edge.tubular(spec.draw),
        wire: spec.wire === true,
        width: spec.renderedWidth(config.strokeWidth),
        rank: edge.zIndex,
        label:
          text === ""
            ? undefined
            : { text, size, positions: lines.slid(edge.key) ?? positions },
      });
    }
    const free = draft?.bends.at(-1);
    // A branch leaves its pipe from a point that no symbol holds.
    if (draft != null && !bodies.has(draft.source.node))
      bodies.set(draft.source.node, {
        key: draft.source.node,
        box: box.construct(draft.source.handle.position, { width: 0, height: 0 }),
        routing: "around",
        keepouts: [],
      });
    let draftTarget = draft?.target ?? null;
    if (draft != null && draftTarget == null && free != null) {
      bodies.set(DRAFT_TARGET, {
        key: DRAFT_TARGET,
        box: box.construct(free, { width: 0, height: 0 }),
        routing: "free",
        keepouts: [],
      });
      draftTarget = {
        node: DRAFT_TARGET,
        handle: { position: free, orientation: "left" },
      };
    }
    if (draft != null && draftTarget != null) {
      // A draft looks like the pipe it becomes.
      const kin = draft.replaces ?? draft.branches;
      const fresh = Edge.REGISTRY.pipe.defaultConfig();
      const like =
        kin == null ? undefined : (configs.get(kin) as Edge.Config | undefined);
      const config = like ?? {
        ...fresh,
        strokeColor:
          inheritedColor(nodeConfigs.get(draft.source.node)) ?? fresh.strokeColor,
      };
      const spec = Edge.resolveSpec(config.variant);
      pipes.push({
        key: Edge.Lines.DRAFT,
        source: draft.source,
        target: draftTarget,
        variant: config.variant,
        bends: draft.bends,
        unfinished: true,
        segments: [],
        strokeWidth: config.strokeWidth,
        color: config.strokeColor,
        tubular: Edge.tubular(spec.draw),
        wire: spec.wire === true,
        width: spec.renderedWidth(config.strokeWidth),
      });
    }
    const laid = Edge.Lines.layout({ bodies, pipes, cache, budget, join: draft?.join });
    const byKey = new Map(laid.map((l) => [l.key, l.points]));
    const meets = new Map<string, xy.XY>();
    for (const pipe of pipes) {
      const points = byKey.get(pipe.key);
      if (points == null) continue;
      for (const [end, at] of [
        [pipe.source, points[0]],
        [pipe.target, points[points.length - 1]],
      ] as const) {
        const body = bodies.get(end.node);
        if (body?.routing === "center" || body?.routing === "under")
          meets.set(end.node, xy.sub(at, box.center(body.box)));
      }
    }
    // A pipe whose symbols both have bodies drops out of layout only when no path
    // reaches it.
    const unrouted = new Set(
      pipes
        .filter(
          (p) =>
            p.unfinished !== true &&
            p.replaced !== true &&
            bodies.has(p.source.node) &&
            bodies.has(p.target.node) &&
            !byKey.has(p.key),
        )
        .map((p) => p.key),
    );
    lines.commit(laid, meets, unrouted, bodies);
  };
  const recomputeRef = useSyncedRef(recompute);
  const scheduleRef = useRef<((force: boolean) => void) | null>(null);

  // React Flow updates its stores many times per interaction, so recomputes coalesce
  // into one per frame. A pan or zoom moves no line, so a frame where no node box or
  // handle changed skips the recompute, unless the router still owes lines.
  useEffect(() => {
    let frame: number | null = null;
    let geometry = "";
    let forced = false;
    const schedule = (force: boolean): void => {
      if (force) forced = true;
      if (frame != null) return;
      frame = requestAnimationFrame(() => {
        frame = null;
        let next = "";
        for (const node of nodesStore.getState().nodeLookup.values()) {
          const { x, y } = node.internals.positionAbsolute;
          next += `;${x},${y},${node.measured.width},${node.measured.height}`;
          const bounds = node.internals.handleBounds;
          for (const h of [...(bounds?.source ?? []), ...(bounds?.target ?? [])])
            next += `,${h.id}:${h.x}:${h.y}`;
        }
        const moved = next !== geometry || forced;
        if (!moved && !Edge.Route.owes(cache)) return;
        geometry = next;
        forced = false;
        recomputeRef.current(moved ? FRAME_BUDGET : undefined);
        if (Edge.Route.owes(cache)) schedule(false);
      });
    };
    scheduleRef.current = schedule;
    const onGeometry = (): void => schedule(false);
    const onInput = (): void => schedule(true);
    const unsubscribers = [
      nodesStore.subscribe(onGeometry),
      keepouts.subscribe(onInput),
      traces.subscribe(onInput),
      starts.subscribe(onInput),
      lines.subscribeInput(onInput),
    ];
    return () => {
      scheduleRef.current = null;
      unsubscribers.forEach((u) => u());
      if (frame != null) cancelAnimationFrame(frame);
    };
  }, [nodesStore, keepouts, traces, starts, lines, recomputeRef, cache]);
  // A change to a line or a symbol lays lines out before paint, within the frame
  // budget, and the scheduler routes the lines the pass left owed. A drag of joined
  // symbols changes pipe configs on each frame, so this pass needs the budget too.
  useLayoutEffect(() => {
    recomputeRef.current(FRAME_BUDGET);
    if (Edge.Route.owes(cache)) scheduleRef.current?.(false);
  }, [edges, configs, nodeConfigs, ends, theme, recomputeRef, cache]);

  return (
    <Keepout.Context value={keepouts}>
      <Node.GroupBox.TraceContext value={traces}>
        <Edge.Lines.Context value={lines}>
          <Node.Handle.OccupiedProvider value={occupied}>
            <Node.Handle.EndsProvider value={ends}>
              <Node.Handle.StartsProvider value={starts}>
                <Edge.Lines.Layer drawOf={drawOf} edges={full} />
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

const drawOf = (variant: string): Edge.Draw => Edge.resolveSpec(variant).draw;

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
