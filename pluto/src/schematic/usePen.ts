// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { deep, id, xy } from "@synnaxlabs/x";
import {
  type ConnectionState,
  useReactFlow,
  useReactFlowStoreApi,
} from "@xyflow/react";
import { type RefObject, useEffect } from "react";

import { CSS } from "@/css";
import { Edge } from "@/schematic/edge";
import type { ElementConfig } from "@/schematic/element";
import { Node } from "@/schematic/node";
import { port } from "@/schematic/port";
import { useSingleDispatch } from "@/schematic/queries";
import { tee } from "@/schematic/tee";
import { useHits } from "@/schematic/useHits";
import { Diagram as Base } from "@/vis/diagram";

/** PULL is how far, in screen pixels, the cursor snaps onto a target or a direction. */
const PULL = 8;

/** SETTLE is how far, in screen pixels, the cursor moves before its direction picks
 * which part of a bend comes first. */
const SETTLE = 6;

/** REACH is how far, in screen pixels, the cursor finds a handle to finish on. */
const REACH = 20;

/** TOUCH is how far, in screen pixels, the cursor finds a pipe to join. */
const TOUCH = 8;

/** DRAWING marks the diagram while a person draws, so the cursor reads as a pen. */
const DRAWING = CSS.BM("lines", "drawing");

/** CONNECTING marks the diagram while a person drags a line out of a handle. A class,
 * unlike a :has() rule, restyles only the elements that depend on it. */
const CONNECTING = CSS.BM("lines", "connecting");

const EDITABLE = CSS.editable(true) || "";

/** HANDLES are the parts of a pipe that a press drags, not branches from. */
const HANDLES = [
  CSS.BE("diagram-edge-handle", "dragger"),
  CSS.BE("diagram-edge", "label"),
]
  .map((c) => `.${c}`)
  .join(", ");

/** PORT is a handle of a symbol. */
const PORT = ".react-flow__handle";

/** BLOCKED are the events that never reach the diagram while a person draws. */
const BLOCKED = ["mousedown", "mouseup", "click", "dblclick"] as const;

/** BRANCH is the key of the point a branch leaves its pipe from while it is drawn. */
const BRANCH = "pluto-pen-branch";

/** Target is the handle a line ends on. A target on the wall of a tank is the pen's to
 * join, since a tank's handles take no connection of their own. */
type Target = Edge.Lines.End & {
  param: string;
  /** wall is true for a target on the wall of a tank. */
  wall?: boolean;
  /** nozzle is the nozzle that forms where the line ends, absent on a handle. */
  nozzle?: schematic.Nozzle;
};

/** Join is what a line dropped at the cursor joins: a handle, or a pipe in a tee. */
interface Join {
  target: Target | null;
  tap: tee.Tap | null;
}

/** Aimed is a join, the node it joins on, and how far from the cursor the handle, pipe,
 * or wall it aims at lies. */
interface Aimed extends Join {
  node?: string;
  d: number;
}

const NOTHING: Join = { target: null, tap: null };

/** closer returns the join on a tank's wall unless the join off the wall lies nearer
 * the cursor. The wall stands for the handles of its own tank. */
const closer = (wall: Aimed | null, off: Aimed | null): Join => {
  if (wall == null) return off ?? NOTHING;
  if (off == null || off.node === wall.node || wall.d <= off.d) return wall;
  return off;
};

/** Connection is a line a person drags out of a handle before they let go. */
interface Connection {
  source: Edge.Lines.End;
  /** param is the key of the handle the line leaves. */
  param: string;
  cursor: xy.XY;
  /** target is the handle under the cursor. */
  target: Target | null;
  /** valid is true when React Flow joins the line to target once it is let go. */
  valid: boolean;
}

/** connectionOf returns the line a person drags out of a handle, in schematic space, or
 * null when they drag none. */
const connectionOf = (c: ConnectionState): Connection | null => {
  if (!c.inProgress) return null;
  const param = c.toHandle?.id;
  return {
    source: {
      node: c.fromNode.id,
      handle: { position: c.from, orientation: c.fromPosition },
    },
    param: c.fromHandle.id ?? "",
    cursor: c.to,
    target:
      c.toNode == null || param == null
        ? null
        : {
            node: c.toNode.id,
            handle: { position: c.to, orientation: c.toPosition },
            param,
          },
    valid: c.isValid === true,
  };
};

/** End names one end of a pipe. */
type End = "source" | "target";

/** Edit is a pipe whose end a person redraws. */
interface Edit {
  pipe: schematic.Edge;
  /** reversed is true when the person moves the source end, so the pen draws from the
   * target. */
  reversed: boolean;
}

interface Session {
  source: Edge.Lines.End;
  /** param is the key of the handle the pipe leaves, or null for a branch. */
  param: string | null;
  /** origin is the point a branch leaves its pipe from. */
  origin: tee.Tap | null;
  /** placed holds the bends after each click, so Backspace steps back one click. */
  placed: xy.XY[][];
  posture: Edge.Pen.Posture;
  /** settled is true once the cursor moved far enough to pick the posture. */
  settled: boolean;
  /** anchor is where the cursor was at the last click. */
  anchor: xy.XY;
  cursor: xy.XY;
  /** target is the handle under the cursor. */
  target: Target | null;
  /** tap is the point on a pipe under the cursor. */
  tap: tee.Tap | null;
  edit: Edit | null;
  /** holding is true while the button that started a branch is down. */
  holding: boolean;
  /** others are the targets of the other lines and the handles, which stay put while
   * a person draws. Null until the first preview. */
  others: Edge.Pen.Targets | null;
}

interface Preview {
  draft: Edge.Lines.Draft | null;
  guides: Edge.Pen.Guide[];
  /** tap is where the pipe joins another pipe, square to it. */
  tap: tee.Tap | null;
}

/**
 * usePen lets a person draw the exact path of a pipe into lines. Dragging from a free
 * handle to a handle connects them through the router. Letting go anywhere else places
 * a bend there, and each click after places more, at 0°, 45°, and 90° only. A click on
 * a handle finishes the pipe, and a click on another pipe joins it in a tee. A click on
 * a handle in use joins the pipe that holds it, through a tee one major grid step out.
 * A line that ends on the wall of a tank forms a nozzle there, snapped to the middle of
 * the side and to the grid, unless a handle of the tank sits where it would form.
 * An ⌥-drag out of a pipe draws a branch. Dragging the end grip of a selected pipe, or
 * a handle that holds one pipe, redraws that end, and letting go of it on empty canvas
 * puts it back. Backspace takes back the last click, Space flips which part of a bend
 * comes first, and Escape or a right click cancels.
 */
export const usePen = (
  lines: Edge.Lines.Store,
  edges: RefObject<schematic.Edge[]>,
  configs: RefObject<Map<string, ElementConfig>>,
  snapRef: RefObject<Base.snap.State | undefined>,
): void => {
  const flow = useReactFlow();
  const store = useReactFlowStoreApi();
  const dispatch = useSingleDispatch();
  const hits = useHits();

  useEffect(() => {
    const width = Edge.Lines.tubeWidth(Edge.REGISTRY.pipe.defaultConfig().strokeWidth);
    const { stub, gap } = Edge.Route.DEFAULT_OPTIONS;
    let drag: Session | null = null;
    let session: Session | null = null;
    // An ⌥-press on a pipe body branches from it. A press on a pipe end moves that end.
    let press: { client: xy.XY; pipe: string; end: End | null } | null = null;
    const nodes = () => store.nodesStore.getState().nodeLookup;
    const portsOf = (node: string): Base.Port[] => {
      const internals = nodes().get(node)?.internals;
      return internals == null ? [] : Base.portsOf(internals);
    };
    const dom = () => store.optionsStore.getState().domNode;
    const scale = (px: number): number => px / flow.getZoom();
    const pipeOf = (key: string): schematic.Edge | undefined =>
      edges.current.find((e) => e.key === key);
    const toFlow = (e: PointerEvent): xy.XY =>
      flow.screenToFlowPosition({ x: e.clientX, y: e.clientY });

    const routingOf = (node: string): Node.Routing | null => {
      const config = configs.current.get(node) as Node.Config | undefined;
      return config == null ? null : Node.routingOf(config);
    };

    // healsOf returns the junction that goes away when the person lets go of a pulled
    // end, if one does.
    const healsOf = (s: Session, tap: tee.Tap | null): string | undefined => {
      if (s.edit == null || (s.target == null && tap == null)) return undefined;
      const { pipe, reversed } = s.edit;
      const left = (reversed ? pipe.source : pipe.target).node;
      const config = configs.current.get(left) as Node.Config | undefined;
      if (config == null || Node.routingOf(config) !== "center") return undefined;
      if (s.target?.node === left) return undefined;
      const joins = Node.heals(config);
      return tee.vanishes(edges.current, left, pipe.key, joins) ? left : undefined;
    };

    const preview = (s: Session): Preview => {
      const placed = s.placed[s.placed.length - 1];
      const draft = (
        bends: xy.XY[],
        invalid: boolean,
        tap: tee.Tap | null,
      ): Edge.Lines.Draft => ({
        source: s.source,
        bends,
        target: s.target,
        invalid,
        replaces: s.edit?.pipe.key,
        branches: s.origin?.pipe.key,
        tees: [s.origin, tap].flatMap((t) => (t == null ? [] : [t.at])),
        heals: healsOf(s, tap),
      });
      if (s.target != null)
        return { draft: draft(placed, false, null), guides: [], tap: null };
      const pull = scale(PULL);
      const from = placed.at(-1) ?? s.source.handle.position;
      const leaving = placed.length === 0;
      const before = placed.at(-2) ?? s.source.handle.position;
      const heading = leaving
        ? Edge.Route.OUTWARD[s.source.handle.orientation]
        : Edge.Pen.heading(before, from);
      const tailTo = (to: xy.XY): xy.XY[] =>
        Edge.Pen.tail({ from, heading, leaving, to, posture: s.posture, pull, stub });
      let tail: xy.XY[] | null = null;
      let guides: Edge.Pen.Guide[] = [];
      let tap: tee.Tap | null = null;
      const joined =
        s.tap == null
          ? null
          : tee.approach({ tap: s.tap, from, heading, leaving, stub, pull });
      if (joined != null) ({ tap, path: tail } = joined);
      if (tail == null) {
        if (s.others == null)
          s.others = Edge.Pen.collect({
            lines: lines.get().filter((l) => l.key !== s.edit?.pipe.key),
            nodes: nodes().values(),
            skip: Edge.Lines.DRAFT,
            width,
            gap,
          });
        const own = Edge.Pen.targetsOf({
          points: [s.source.handle.position, ...placed],
          parts: [],
          width,
          gap,
        });
        const targets = {
          x: [...own.x, ...s.others.x],
          y: [...own.y, ...s.others.y],
        };
        const snapped = Edge.Pen.snap(s.cursor, targets, pull);
        tail = tailTo(snapped.at);
        guides = snapped.guides;
      }
      if (placed.length + tail.length === 0) return { draft: null, guides: [], tap };
      const parts = [from, ...tail];
      let invalid = false;
      for (const node of nodes().values()) {
        const routing = routingOf(node.id);
        if (node.id === s.source.node || (routing !== "around" && routing !== "under"))
          continue;
        const b = Base.internalNodeBox(node);
        for (let i = 1; i < parts.length; i++)
          if (Edge.Pen.through(parts[i - 1], parts[i], b)) invalid = true;
      }
      return { draft: draft([...placed, ...tail], invalid, tap), guides, tap };
    };

    const show = (s: Session): void => {
      const { draft, guides } = preview(s);
      lines.setDraft(draft);
      lines.setGuides(guides);
    };

    const clear = (): void => {
      lines.setDraft(null);
      lines.setGuides([]);
    };

    const settle = (s: Session): void => {
      if (s.settled) return;
      const d = xy.sub(s.cursor, s.anchor);
      if (Math.hypot(d.x, d.y) <= scale(SETTLE)) return;
      s.posture = Math.abs(d.x) >= Math.abs(d.y) ? "x" : "y";
      s.settled = true;
    };

    // handleNear returns the handle nearest the cursor within reach, among the free
    // ones or the ones in use.
    const handleNear = (s: Session, free: boolean): Target | null => {
      let best: Target | null = null;
      let reach = scale(REACH);
      const moving = s.edit?.pipe.key;
      for (const node of nodes().values()) {
        const ports = Base.portsOf(node.internals);
        for (const { param, ...handle } of ports) {
          const d = xy.distance(handle.position, s.cursor);
          if (d >= reach) continue;
          const at = { node: node.id, param };
          if (port.free(edges.current, s.source.node, at, ports, moving) !== free)
            continue;
          reach = d;
          best = { node: node.id, handle, param };
        }
      }
      return best;
    };

    // joinable returns the pipes a line may join in a tee. A pipe whose end moves hides
    // while it is redrawn, and a branch never joins the pipe it leaves.
    const joinable = (s: Session): schematic.Edge[] =>
      edges.current.filter(
        (e) => e.key !== s.edit?.pipe.key && e.key !== s.origin?.pipe.key,
      );

    const tapNear = (s: Session): tee.Tap | null =>
      tee.nearest({
        lines: lines.get(),
        pipes: joinable(s),
        cursor: s.cursor,
        reach: scale(TOUCH),
        margin: stub,
      });

    // joinAt returns where a line dropped on a handle in use joins: a tap on the pipe
    // that holds its port, one major grid step out from it.
    const joinAt = (s: Session, at: Target): tee.Tap | null => {
      if (at.node === s.source.node) return null;
      const [held] = port.endsAt(joinable(s), at, portsOf(at.node));
      const line = held == null ? undefined : lines.line(held.pipe.key);
      if (held == null || line == null) return null;
      return tee.away({
        pipe: held.pipe,
        points: line.points,
        from: held.pipe[held.end],
        position: at.handle.position,
        margin: stub,
      });
    };

    // offWall returns what a line dropped at the cursor joins away from a tank's wall:
    // the free handle, else a tee on the pipe that holds the handle in use, else a tee
    // on a pipe it touches.
    const offWall = (
      s: Session,
      free: Target | null,
      taken: Target | null,
    ): Aimed | null => {
      const from = (p: xy.XY): number => xy.distance(p, s.cursor);
      if (free != null) {
        // React Flow connects no handle of a tank, so the pen joins one as it joins the
        // wall, from the handle's own point: React Flow ends a line it refuses at the
        // cursor.
        const internals =
          tankOf(free.node) == null ? undefined : nodes().get(free.node)?.internals;
        const handle =
          internals == null ? null : Base.resolveEndpoint(internals, free.param);
        const target: Target = handle == null ? free : { ...free, handle, wall: true };
        return { target, tap: null, node: free.node, d: from(target.handle.position) };
      }
      const held = taken == null ? null : joinAt(s, taken);
      if (held != null && taken != null)
        return {
          target: null,
          tap: held,
          node: taken.node,
          d: from(taken.handle.position),
        };
      const tap = tapNear(s);
      return tap == null ? null : { target: null, tap, d: from(tap.at) };
    };

    // moving returns the handle that the end a person pulls leaves, if they pull one.
    const moving = (s: Session): schematic.Handle | null => {
      if (s.edit == null) return null;
      const { pipe, reversed } = s.edit;
      return reversed ? pipe.source : pipe.target;
    };

    const tankOf = (node: string): schematic.TankNodeConfig | null => {
      const config = configs.current.get(node);
      return config?.variant === "tank" ? config : null;
    };

    // wallNear returns what a line dropped at the cursor joins on the wall of a tank:
    // a nozzle that forms there, else a handle of the tank where the nozzle would form,
    // or the pipe that holds that handle in a tee. It returns null away from a wall.
    const wallNear = (s: Session): Aimed | null => {
      const halfOf = (e: schematic.Edge): number =>
        Edge.resolveSpec(e.config.variant).renderedWidth(e.config.strokeWidth) / 2;
      // The line takes the width of the pipe it redraws or branches from.
      const kin = s.edit?.pipe ?? s.origin?.pipe;
      const half = kin == null ? width / 2 : halfOf(kin);
      const grid = snapRef.current?.disabled === false ? Base.snap.GRID : undefined;
      let nearest = Infinity;
      let found: { node: string; spot: Node.Tank.Spot; at: xy.XY } | null = null;
      for (const node of nodes().values()) {
        const config = tankOf(node.id);
        if (config == null || node.id === s.source.node) continue;
        // The node's border holds the tank, so its handles sit inside the border.
        const { width: inner } = config.dimensions;
        const border = Math.max(0, ((node.measured.width ?? inner) - inner) / 2);
        const origin = xy.translate(node.internals.positionAbsolute, border);
        const spot = Node.Tank.spot({
          outline: config,
          cursor: xy.sub(s.cursor, origin),
          origin,
          grid,
          pull: scale(PULL),
          reach: scale(REACH),
          half,
        });
        if (spot == null) continue;
        const at = xy.translate(origin, spot.point);
        const d = xy.distance(at, s.cursor);
        if (d >= nearest) continue;
        nearest = d;
        found = { node: node.id, spot, at };
      }
      if (found == null) return null;
      const { node, spot, at } = found;
      const d = nearest;
      const internals = nodes().get(node)?.internals;
      const stored = tankOf(node)?.nozzles ?? {};
      const leaving = moving(s);
      // A handle that goes away once the line forms its nozzle, a default point with
      // no pipe or a nozzle the pulled end leaves, holds the line only where it sits.
      // Any other keeps the new nozzle clear of its fillets.
      let best: { at: Base.Port; free: boolean; d: number } | null = null;
      const ports = internals == null ? [] : Base.portsOf(internals);
      for (const p of ports) {
        const h = { node, param: p.param };
        const free = port.free(
          edges.current,
          s.source.node,
          h,
          ports,
          s.edit?.pipe.key,
        );
        const left = leaving?.node === node && leaving.param === p.param;
        const goes =
          free &&
          (Object.keys(stored).length === 0 ||
            (left && stored[p.param]?.blind !== true));
        // A new nozzle keeps clear of the fillets of the pipe that holds the handle.
        const holder = edges.current.find(
          (e) =>
            (e.source.node === node && e.source.param === p.param) ||
            (e.target.node === node && e.target.param === p.param),
        );
        const held = holder == null ? half : halfOf(holder);
        const radius = goes ? scale(PULL) : Node.Tank.clearance(half, held);
        const d = xy.distance(p.position, at);
        if (d <= radius && (best == null || d < best.d)) best = { at: p, free, d };
      }
      if (best == null) {
        const handle = { position: at, orientation: spot.nozzle.edge };
        return {
          target: { node, handle, param: "", wall: true, nozzle: spot.nozzle },
          tap: null,
          node,
          d,
        };
      }
      const { param, ...handle } = best.at;
      const target: Target = { node, handle, param, wall: true };
      if (best.free) return { target, tap: null, node, d };
      return { target: null, tap: joinAt(s, target), node, d };
    };

    const aim = (s: Session): void => {
      const free = handleNear(s, true);
      const taken = free == null ? handleNear(s, false) : null;
      ({ target: s.target, tap: s.tap } = closer(wallNear(s), offWall(s, free, taken)));
      if (s.origin == null || s.placed[s.placed.length - 1].length > 0) return;
      const facing = tee.side(s.origin, s.cursor);
      if (facing != null) s.source.handle.orientation = facing;
    };

    const inside = (e: Event): boolean =>
      e.target instanceof globalThis.Node && dom()?.contains(e.target) === true;

    const stop = (e: Event): void => {
      e.preventDefault();
      e.stopImmediatePropagation();
    };

    const end = (): void => {
      session = null;
      detach();
      clear();
    };

    const commit = (s: Session): void => {
      const { draft } = preview(s);
      if (draft == null) return;
      s.placed.push(draft.bends);
      s.settled = false;
      s.anchor = s.cursor;
      show(s);
    };

    // fresh returns a pipe as it stands now, or null when an undo or a collaborator
    // removed it or moved its path since the session copied it.
    const fresh = (pipe: schematic.Edge): schematic.Edge | null => {
      const now = pipeOf(pipe.key);
      if (now == null) return null;
      const shape = (e: schematic.Edge) => [
        e.source,
        e.target,
        e.config.bends,
        e.config.segments,
      ];
      return deep.equal(shape(now), shape(pipe)) ? now : null;
    };

    // form returns the actions that place nozzle on the wall of tank under key. The
    // first nozzle of a tank also keeps each default point that holds a pipe, but not
    // the one that the pulled end leaves.
    const form = (
      s: Session,
      tank: string,
      key: string,
      nozzle: schematic.Nozzle,
    ): schematic.Action[] => {
      const config = tankOf(tank);
      if (config == null) return [];
      const held = new Set(
        edges.current.flatMap((e) => {
          let ends = [e.source, e.target];
          if (e.key === s.edit?.pipe.key)
            ends = [s.edit.reversed ? e.target : e.source];
          return ends.filter((h) => h.node === tank).map((h) => h.param);
        }),
      );
      const nozzles = Node.Tank.add(config.nozzles, held, key, nozzle);
      return schematic.setChanged({
        key: tank,
        base: config,
        next: { ...config, nozzles },
      });
    };

    const finish = (s: Session): void => {
      const origin = s.origin == null ? null : fresh(s.origin.pipe);
      const edited = s.edit == null ? null : fresh(s.edit.pipe);
      if ((s.origin != null && origin == null) || (s.edit != null && edited == null)) {
        end();
        return;
      }
      const { tap } = preview(s);
      const actions: schematic.Action[] = [];
      let target: schematic.Handle;
      const line = lines.line(Edge.Lines.DRAFT);
      if (s.target?.nozzle != null) {
        const key = id.create();
        actions.push(...form(s, s.target.node, key, s.target.nozzle));
        target = { node: s.target.node, param: key };
      } else if (s.target != null)
        target = { node: s.target.node, param: s.target.param };
      else if (tap != null) {
        const before = line?.points.at(-2);
        const from = before == null ? null : tee.side(tap, before);
        if (from == null) return;
        const t = tee.tee(tap, from);
        actions.push(...t.actions);
        target = t.end;
      } else return;
      let source: schematic.Handle = { node: s.source.node, param: s.param ?? "" };
      if (s.origin != null && origin != null) {
        const t = tee.tee({ ...s.origin, pipe: origin }, s.source.handle.orientation);
        actions.push(...t.actions);
        source = t.end;
      }
      const routed =
        s.target != null &&
        s.origin == null &&
        s.placed[s.placed.length - 1].length === 0;
      const bends =
        routed || line == null ? [] : Edge.Pen.clean(line.points).slice(1, -1);
      if (s.edit != null && edited != null) {
        const { reversed } = s.edit;
        const ends = reversed
          ? { source: target, target: edited.target }
          : { source: edited.source, target };
        actions.push(
          schematic.removeEdge({ key: edited.key }),
          schematic.addEdge({
            edge: {
              ...edited,
              ...ends,
              config: {
                ...edited.config,
                bends: reversed ? bends.toReversed() : bends,
                segments: [],
              },
            },
          }),
        );
      } else {
        // A branch takes the look of the pipe it leaves, but not its label.
        const blank = Edge.REGISTRY.pipe.defaultConfig();
        const medium = origin ?? tap?.pipe;
        const config = medium?.config ?? blank;
        actions.push(
          schematic.addEdge({
            edge: {
              key: id.create(),
              source,
              target,
              config: { ...config, bends, segments: [], label: blank.label },
            },
          }),
        );
      }
      dispatch(actions);
      end();
    };

    const onPointerMove = (e: PointerEvent): void => {
      const s = session;
      if (s == null || !inside(e)) return;
      s.cursor = toFlow(e);
      aim(s);
      settle(s);
      show(s);
    };

    const onPointerDown = (e: PointerEvent): void => {
      const s = session;
      if (s == null) return;
      if (!inside(e)) return end();
      if (e.button !== 0) return;
      stop(e);
      if (s.target != null || preview(s).tap != null) finish(s);
      else commit(s);
    };

    const onPointerUp = (e: PointerEvent): void => {
      const s = session;
      if (s == null || (!s.holding && !inside(e))) return;
      stop(e);
      if (!s.holding) return;
      s.holding = false;
      if (s.target != null || preview(s).tap != null) return finish(s);
      // An end never stays loose, so a pulled end let go on empty canvas goes back.
      if (s.edit != null) return end();
      if (xy.distance(s.cursor, s.anchor) > scale(SETTLE)) commit(s);
    };

    const onBlocked = (e: Event): void => {
      if (session != null && inside(e)) stop(e);
    };

    const onContextMenu = (e: MouseEvent): void => {
      if (session == null || !inside(e)) return;
      stop(e);
      end();
    };

    const onKeyDown = (e: KeyboardEvent): void => {
      const s = session ?? drag;
      if (s == null || isInputOrContentEditable(e)) return;
      if (e.key === " ") {
        stop(e);
        s.posture = Edge.Pen.flip(s.posture);
        s.settled = true;
        show(s);
        return;
      }
      if (session == null) return;
      if (e.key === "Escape") {
        stop(e);
        end();
      } else if (e.key === "Backspace" || e.key === "Delete") {
        stop(e);
        if (session.placed.length <= 1) return end();
        session.placed.pop();
        session.settled = false;
        session.anchor = session.cursor;
        show(session);
      }
    };

    const attach = (): void => {
      dom()?.classList.add(DRAWING);
      window.addEventListener("pointermove", onPointerMove, true);
      window.addEventListener("pointerdown", onPointerDown, true);
      window.addEventListener("pointerup", onPointerUp, true);
      window.addEventListener("contextmenu", onContextMenu, true);
      window.addEventListener("blur", end);
      for (const type of BLOCKED) window.addEventListener(type, onBlocked, true);
    };

    const detach = (): void => {
      dom()?.classList.remove(DRAWING);
      window.removeEventListener("pointermove", onPointerMove, true);
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("pointerup", onPointerUp, true);
      window.removeEventListener("contextmenu", onContextMenu, true);
      window.removeEventListener("blur", end);
      for (const type of BLOCKED) window.removeEventListener(type, onBlocked, true);
    };

    // An ⌥-press on a pipe becomes a branch once it moves. A press that stays still
    // reaches the diagram as a click and selects the pipe. A press on an end grip, or
    // on a port that holds one pipe, moves the end of that pipe once it moves.
    const onPress = (e: PointerEvent): void => {
      press = null;
      if (session != null || drag != null || e.button !== 0 || !inside(e)) return;
      if (dom()?.classList.contains(EDITABLE) !== true) return;
      if (!(e.target instanceof Element)) return;
      const client = { x: e.clientX, y: e.clientY };
      const grip = e.target.closest(`[${Edge.Segmented.END_ATTRIBUTE}]`);
      if (grip != null) {
        const pipe = grip.getAttribute(Edge.Segmented.PIPE_ATTRIBUTE);
        const end = grip.getAttribute(Edge.Segmented.END_ATTRIBUTE) as End;
        if (pipe == null) return;
        stop(e);
        press = { client, pipe, end };
        return;
      }
      const handle = e.target.closest(PORT);
      if (handle != null) {
        const node = handle.getAttribute("data-nodeid");
        const param = handle.getAttribute("data-handleid");
        if (node == null || param == null) return;
        const held = port.endsAt(edges.current, { node, param }, portsOf(node));
        if (held.length !== 1) return;
        stop(e);
        const [{ pipe, end }] = held;
        press = { client, pipe: pipe.key, end };
        return;
      }
      if (e.target.closest(HANDLES) != null || !e.altKey) return;
      // The box around a selection covers its pipes, so a press in it finds the pipe by
      // position. Holding back the mouse events keeps the box from dragging the
      // selection, and a press that stays still still clicks the pipe.
      if (e.target.closest(Base.BOX_SELECTOR) != null) {
        const pipe = hits.itemAt(client);
        if (pipe == null || pipeOf(pipe) == null) return;
        e.preventDefault();
        press = { client, pipe, end: null };
        return;
      }
      const pipe = e.target.closest(".react-flow__edge")?.getAttribute("data-id");
      if (pipe != null) press = { client, pipe, end: null };
    };

    const onPressMove = (e: PointerEvent): void => {
      const p = press;
      if (p == null) return;
      if (e.buttons !== 1) {
        press = null;
        return;
      }
      if (xy.distance(p.client, { x: e.clientX, y: e.clientY }) <= SETTLE) return;
      press = null;
      if (p.end != null) return moveEnd(p.pipe, p.end, e);
      const line = lines.line(p.pipe);
      const pipe = pipeOf(p.pipe);
      if (line == null || pipe == null) return;
      const at = flow.screenToFlowPosition(p.client);
      const origin = tee.touch({
        pipe,
        points: line.points,
        cursor: at,
        reach: scale(REACH),
        margin: stub,
      });
      const cursor = toFlow(e);
      const facing = origin == null ? null : tee.side(origin, cursor);
      if (origin == null || facing == null) return;
      stop(e);
      session = {
        source: { node: BRANCH, handle: { position: origin.at, orientation: facing } },
        param: null,
        origin,
        placed: [[]],
        posture: "x",
        settled: false,
        anchor: origin.at,
        cursor,
        target: null,
        tap: null,
        edit: null,
        holding: true,
        others: null,
      };
      attach();
      aim(session);
      settle(session);
      show(session);
    };

    // The pen draws from the end that stays, through the corners the pipe shows. They
    // differ from the stored ones once a moved symbol carried them.
    const start = (c: Connection, edit: Edit | null): Session => {
      const bends =
        edit == null || edit.pipe.config.bends.length === 0
          ? []
          : (lines.line(edit.pipe.key)?.points.slice(1, -1) ?? []);
      const kept = edit?.reversed === true ? bends.toReversed() : bends;
      return {
        source: c.source,
        param: c.param,
        origin: null,
        placed: [[], ...kept.map((_, i) => kept.slice(0, i + 1))],
        posture: "x",
        settled: false,
        anchor: kept.at(-1) ?? c.source.handle.position,
        cursor: c.cursor,
        target: null,
        tap: null,
        edit,
        holding: false,
        others: null,
      };
    };

    const moveEnd = (key: string, end: End, e: PointerEvent): void => {
      const pipe = pipeOf(key);
      if (pipe == null) return;
      const fixed = end === "source" ? pipe.target : pipe.source;
      const node = nodes().get(fixed.node);
      const handle =
        node == null ? null : Base.resolveEndpoint(node.internals, fixed.param);
      if (handle == null) return;
      stop(e);
      const c = {
        source: { node: fixed.node, handle },
        param: fixed.param,
        cursor: toFlow(e),
        target: null,
        valid: false,
      };
      session = { ...start(c, { pipe, reversed: end === "source" }), holding: true };
      attach();
      aim(session);
      settle(session);
      show(session);
    };

    const onConnection = (c: Connection | null): void => {
      if (c != null) {
        if (drag == null) drag = start(c, null);
        drag.source = c.source;
        drag.cursor = c.cursor;
        const free =
          c.target != null &&
          port.free(edges.current, c.source.node, c.target, portsOf(c.target.node));
        // React Flow joins a line to a handle it finds valid on the same move, so the
        // pen gives way to it.
        ({ target: drag.target, tap: drag.tap } = c.valid
          ? { target: c.target, tap: null }
          : closer(
              wallNear(drag),
              offWall(drag, free ? c.target : null, free ? null : c.target),
            ));
        settle(drag);
        show(drag);
        return;
      }
      const last = drag;
      drag = null;
      if (last == null) return;
      // A new pipe released on a handle connects through the diagram, except on a tank,
      // whose wall the pen joins.
      if (last.target != null && last.target.wall !== true) return clear();
      if (last.target != null || preview(last).tap != null) return finish(last);
      const moved =
        xy.distance(
          last.cursor,
          last.placed.at(-1)?.at(-1) ?? last.source.handle.position,
        ) > scale(SETTLE);
      const bends = moved ? (preview(last).draft?.bends ?? []) : [];
      session = {
        ...last,
        placed: bends.length > 0 ? [...last.placed, bends] : last.placed,
        settled: false,
        anchor: last.cursor,
      };
      attach();
      show(session);
    };

    // The pen sets both of its classes in place. A class from React would rewrite the
    // className when it changes, and drop the other.
    const unsubscribe = store.connectionStore.subscribe(({ connection }, prev) => {
      if (connection === prev.connection) return;
      dom()?.classList.toggle(CONNECTING, connection.inProgress);
      onConnection(connectionOf(connection));
    });
    window.addEventListener("keydown", onKeyDown, true);
    window.addEventListener("pointerdown", onPress, true);
    window.addEventListener("pointermove", onPressMove, true);
    return () => {
      unsubscribe();
      dom()?.classList.remove(CONNECTING);
      window.removeEventListener("keydown", onKeyDown, true);
      window.removeEventListener("pointerdown", onPress, true);
      window.removeEventListener("pointermove", onPressMove, true);
      detach();
      clear();
    };
  }, [lines, edges, configs, flow, store, dispatch, hits, snapRef]);
};
