// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, schematic } from "@synnaxlabs/client";
import { box, id, location, xy } from "@synnaxlabs/x";
import { type InternalNode, useReactFlow, useReactFlowStoreApi } from "@xyflow/react";
import { type RefObject, useEffect } from "react";

import { Edge } from "@/schematic/edge";
import type { ElementConfig } from "@/schematic/element";
import { Node } from "@/schematic/node";
import { useDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { tee } from "@/schematic/tee";
import { nearestWall } from "@/schematic/wall";
import { Diagram as Base } from "@/vis/diagram";

/** TOUCH is how far, in screen pixels, a dropped symbol finds a pipe to join. */
const TOUCH = 12;

/** NECK is how far out of the wall a joined agitator's mount stands: one grid step,
 * the length of the neck pipe between them. */
const NECK = Base.snap.GRID;

/** TURN is the orientation that runs a symbol along each axis. */
const TURN = { x: "left", y: "top" } as const;

/** Landing is a symbol a gesture put down, waiting to be measured to join a pipe. */
interface Landing {
  key: string | null;
  /** from is where the symbol was before the gesture, or null for a new symbol. */
  from: xy.XY | null;
  /** probe is the point a pipe must pass near, or null for the symbol's center. */
  probe: xy.XY | null;
  /** known holds the symbols that existed before a drop, to find the new one. */
  known: Set<string>;
  /** paths are the lines before the gesture. Pipes route around a symbol that lands on
   * them, so the paths after it no longer pass under the symbol. */
  paths: Edge.Lines.Line[];
  /** turned is the axis the gesture turned the symbol to, or null before a turn. */
  turned: "x" | "y" | null;
  /** gesture opens when the gesture starts. The splice gathers it, so one undo takes
   * back the move or drop that put the symbol down with the splice. */
  gesture: actions.Transaction<schematic.Action>;
  /** tx holds a turn until its splice lands, so undo takes back both as one step. */
  tx: actions.Transaction<schematic.Action> | null;
}

/**
 * useSplice runs a pipe through a symbol that a person drops onto it, from the symbol
 * list or by dragging a symbol that has no pipes. The symbol turns to run along the
 * pipe when it can, and moves square onto it. An agitator that lands with its mount,
 * or the pointer that drops it, near the wall of a tank joins it as a pipe end does:
 * it takes a free nozzle there or forms one, moves to stand one grid step over it, and
 * a neck pipe joins the two.
 */
export const useSplice = (
  lines: Edge.Lines.Store,
  edges: RefObject<schematic.Edge[]>,
  configs: RefObject<Map<string, ElementConfig>>,
  snapRef: RefObject<Base.snap.State | undefined>,
): void => {
  const flow = useReactFlow();
  const store = useReactFlowStoreApi();
  const key = Scope.use();
  const { beginTransaction } = useDispatch();

  useEffect(() => {
    const { stub } = Edge.Route.DEFAULT_OPTIONS;
    let landing: Landing | null = null;
    let frame = 0;
    const nodes = () => store.nodesStore.getState().nodeLookup;
    const dom = () => store.optionsStore.getState().domNode;
    const inside = (e: Event): boolean =>
      e.target instanceof globalThis.Node && dom()?.contains(e.target) === true;

    const tube = Edge.Lines.tubeWidth(Edge.REGISTRY.pipe.defaultConfig().strokeWidth);

    // mountOn returns the actions that join a mount that lands to the wall of the
    // nearest tank it faces, or null when it is not a mount or no tank's wall is near
    // probe, or near its handle when it has no probe. A nozzle that a pipe holds there
    // keeps the mount where it landed.
    const mountOn = (
      node: InternalNode,
      probe: xy.XY | null,
    ): schematic.Action[] | null => {
      const config = configs.current.get(node.id);
      if (
        config?.variant !== "symbol" ||
        config.spec.type !== "builtin" ||
        !Node.mounted(config.spec.name)
      )
        return null;
      const [mount] = Base.portsOf(node.internals);
      if (mount == null) return null;
      const side = location.swap(mount.orientation);
      const wall = nearestWall({
        nodes: nodes().values(),
        configs: configs.current,
        edges: edges.current,
        source: node.id,
        cursor: probe ?? mount.position,
        zoom: flow.getZoom(),
        snap: snapRef.current,
        half: tube / 2,
        side,
      });
      if (wall == null || wall.handle?.free === false) return null;
      const { tank, config: base, spot, at, handle } = wall;
      const out: schematic.Action[] = [];
      let param: string;
      let end = at;
      if (handle != null) {
        param = handle.port.param;
        end = handle.port.position;
      } else {
        param = id.create();
        const held = new Set(
          edges.current.flatMap((e) =>
            [e.source, e.target].filter((h) => h.node === tank).map((h) => h.param),
          ),
        );
        out.push(
          ...schematic.setChanged({
            key: tank,
            base,
            next: {
              ...base,
              nozzles: Node.Tank.add(base.nozzles, held, param, spot.nozzle),
            },
          }),
        );
      }
      const stand = xy.translate(end, xy.scale(Edge.Route.OUTWARD[side], NECK));
      const blank = Edge.REGISTRY.pipe.defaultConfig();
      return [
        schematic.setNodePosition({
          key: node.id,
          position: xy.translate(node.position, xy.sub(stand, mount.position)),
        }),
        ...out,
        schematic.addEdge({
          edge: {
            key: id.create(),
            source: { node: node.id, param: mount.param },
            target: { node: tank, param },
            config: { ...blank, bends: [], segments: [] },
          },
        }),
      ];
    };

    const inlineOf = (node: InternalNode): tee.Inline => ({
      key: node.id,
      position: node.position,
      ports: Base.portsOf(node.internals),
    });

    const tapAt = (l: Landing, cursor: xy.XY, reach: number): tee.Tap | null =>
      tee.nearest({
        lines: l.paths,
        pipes: edges.current,
        cursor,
        reach,
        margin: stub,
      });

    // Returns false while the landing waits for the symbol to be measured.
    const land = (l: Landing): boolean => {
      if (l.key == null)
        l.key = [...nodes().keys()].find((k) => !l.known.has(k)) ?? null;
      const node = l.key == null ? undefined : nodes().get(l.key);
      if (node == null) return true;
      if (node.internals.handleBounds == null) return false;
      if (l.from != null && xy.equals(node.position, l.from)) return true;
      if (
        edges.current.some(
          (e) => e.source.node === node.id || e.target.node === node.id,
        )
      )
        return true;
      const mounted = mountOn(node, l.probe);
      if (mounted != null) {
        const tx = l.tx ?? beginTransaction({ key });
        l.tx = null;
        tx.add(mounted);
        void tx.commit();
        void l.gesture.commit({ gathers: true });
        return true;
      }
      const inline = inlineOf(node);
      if (l.turned != null && tee.axisOf(inline) !== l.turned) return false;
      const b = Base.internalNodeBox(node);
      const tap =
        l.probe == null
          ? tapAt(l, box.center(b), Math.max(box.width(b), box.height(b)) / 2)
          : tapAt(l, l.probe, TOUCH / flow.getZoom());
      if (tap == null) return true;
      const spliced = tee.splice(tap, inline, l.probe != null);
      if (spliced != null) {
        const tx = l.tx ?? beginTransaction({ key });
        l.tx = null;
        tx.add(spliced);
        void tx.commit();
        void l.gesture.commit({ gathers: true });
        return true;
      }
      const config = configs.current.get(node.id);
      if (
        l.turned != null ||
        tee.axisOf(inline) == null ||
        config == null ||
        !("orientation" in config)
      )
        return true;
      const along = tee.axisAt(tap);
      l.tx = beginTransaction({ key });
      l.tx.add(
        schematic.setChanged({
          key: node.id,
          base: config,
          next: { ...config, orientation: TURN[along] },
        }),
      );
      l.turned = along;
      if (l.probe == null) l.probe = tap.at;
      l.from = null;
      return false;
    };

    // A turn whose splice never lands goes back.
    const drop = (): void => {
      cancelAnimationFrame(frame);
      landing?.tx?.abort();
      landing?.gesture.abort();
      landing = null;
    };

    const check = (): void => {
      if (landing != null && land(landing)) drop();
    };

    // The landing starts a frame after the gesture, once the diagram holds the move or
    // drop that ends it. The symbol settles before the splice, so undo takes back both.
    const watch = (l: Landing): void => {
      drop();
      frame = requestAnimationFrame(() => {
        landing = l;
        check();
      });
    };

    let pressed: Pick<Landing, "key" | "from" | "paths" | "gesture"> | null = null;

    const release = (): void => {
      pressed?.gesture.abort();
      pressed = null;
    };

    const onPointerDown = (e: PointerEvent): void => {
      drop();
      release();
      if (e.button !== 0 || !inside(e) || !(e.target instanceof Element)) return;
      if (e.target.closest(".react-flow__handle") != null) return;
      const id = e.target.closest(".react-flow__node")?.getAttribute("data-id");
      const node = id == null ? undefined : nodes().get(id);
      if (id != null && node != null)
        pressed = {
          key: id,
          from: node.position,
          paths: lines.get(),
          gesture: beginTransaction({ key }),
        };
    };

    const onPointerUp = (): void => {
      const p = pressed;
      pressed = null;
      if (p == null) return;
      const selected = [...nodes().values()].filter((n) => n.selected === true);
      if (selected.some((n) => n.id !== p.key)) {
        p.gesture.abort();
        return;
      }
      watch({ ...p, probe: null, known: new Set(), turned: null, tx: null });
    };

    const onDrop = (e: DragEvent): void => {
      if (!inside(e)) return;
      watch({
        key: null,
        from: null,
        probe: flow.screenToFlowPosition({ x: e.clientX, y: e.clientY }),
        known: new Set(nodes().keys()),
        paths: lines.get(),
        turned: null,
        gesture: beginTransaction({ key }),
        tx: null,
      });
    };

    // A symbol that lands waits on the measures of its handles.
    const unsubscribe = store.nodesStore.subscribe(check);
    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("pointerup", onPointerUp, true);
    window.addEventListener("drop", onDrop, true);
    return () => {
      unsubscribe();
      drop();
      release();
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("pointerup", onPointerUp, true);
      window.removeEventListener("drop", onDrop, true);
    };
  }, [lines, edges, configs, snapRef, flow, store, key, beginTransaction]);
};
