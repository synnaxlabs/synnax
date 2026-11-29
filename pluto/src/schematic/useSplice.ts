// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type actions, schematic } from "@synnaxlabs/client";
import { box, xy } from "@synnaxlabs/x";
import { type InternalNode, useReactFlow, useReactFlowStoreApi } from "@xyflow/react";
import { type RefObject, useEffect } from "react";

import { Edge } from "@/schematic/edge";
import type { ElementConfig } from "@/schematic/element";
import { useDispatch } from "@/schematic/queries";
import { Scope } from "@/schematic/scope";
import { axisOf, type Inline, splice, type Tap, touch } from "@/schematic/tee";
import { Diagram as Base } from "@/vis/diagram";

/** TOUCH is how far, in screen pixels, a dropped symbol finds a pipe to join. */
const TOUCH = 12;

/** FRAMES is how many frames a gesture waits for the symbol it moved to settle. */
const FRAMES = 30;

/** TURN is the orientation that runs a symbol along each axis. */
const TURN = { x: "left", y: "top" } as const;

/** Landing is a symbol a gesture put down, waiting until it settles to join a pipe. */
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
  /** last is where the symbol was a frame ago, so it lands once it holds still. */
  last: xy.XY | null;
  frames: number;
  /** turned is the axis the gesture turned the symbol to, or null before a turn. */
  turned: "x" | "y" | null;
  /** tx holds a turn until its splice lands, so undo takes back both as one step. */
  tx: actions.Transaction<schematic.Action> | null;
}

/**
 * useSplice runs a pipe through a symbol that a person drops onto it, from the symbol
 * list or by dragging a symbol that has no pipes. The symbol turns to run along the
 * pipe when it can, and moves square onto it.
 */
export const useSplice = (
  lines: Edge.Lines.Store,
  edges: RefObject<schematic.Edge[]>,
  configs: RefObject<Map<string, ElementConfig>>,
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
      e.target instanceof Node && dom()?.contains(e.target) === true;

    const inlineOf = (node: InternalNode): Inline => ({
      key: node.id,
      position: node.position,
      ports: [
        ...(node.internals.handleBounds?.source ?? []),
        ...(node.internals.handleBounds?.target ?? []),
      ].flatMap((h) => {
        const param = h.id ?? "";
        const end = Base.resolveEndpoint(node.internals, param);
        return end == null ? [] : [{ param, ...end }];
      }),
    });

    const tapAt = (
      paths: Edge.Lines.Line[],
      probe: xy.XY,
      reach: number,
    ): Tap | null => {
      let best: Tap | null = null;
      for (const line of paths) {
        const pipe = edges.current.find((e) => e.key === line.key);
        if (pipe == null) continue;
        const t = touch({
          pipe,
          points: line.points,
          cursor: probe,
          reach,
          margin: stub,
        });
        if (t == null) continue;
        reach = xy.distance(t.at, probe);
        best = t;
      }
      return best;
    };

    // Returns true once the landing needs no more frames.
    const land = (l: Landing): boolean => {
      if (l.key == null)
        l.key = [...nodes().keys()].find((k) => !l.known.has(k)) ?? null;
      const node = l.key == null ? undefined : nodes().get(l.key);
      if (node?.internals.handleBounds == null) return false;
      if (l.from != null && xy.equals(node.position, l.from)) return false;
      const still = l.last != null && xy.equals(node.position, l.last);
      l.last = node.position;
      if (!still) return false;
      if (
        edges.current.some(
          (e) => e.source.node === node.id || e.target.node === node.id,
        )
      )
        return true;
      const inline = inlineOf(node);
      if (l.turned != null && axisOf(inline) !== l.turned) return false;
      const b = Base.internalNodeBox(node);
      const tap =
        l.probe == null
          ? tapAt(l.paths, box.center(b), Math.max(box.width(b), box.height(b)) / 2)
          : tapAt(l.paths, l.probe, TOUCH / flow.getZoom());
      if (tap == null) return true;
      const spliced = splice(tap, inline, l.probe != null);
      if (spliced != null) {
        const tx = l.tx ?? beginTransaction({ key });
        l.tx = null;
        tx.add(spliced);
        // One undo takes back the splice and the move or drop that put the symbol down.
        void tx.commit({ follows: true });
        return true;
      }
      const config = configs.current.get(node.id);
      if (
        l.turned != null ||
        axisOf(inline) == null ||
        config == null ||
        !("orientation" in config)
      )
        return true;
      const [p0, p1] = [tap.points[tap.part], tap.points[tap.part + 1]];
      const along = Math.abs(p0.y - p1.y) < 0.01 ? "x" : "y";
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
      l.last = null;
      l.frames = 0;
      return false;
    };

    // A turn whose splice never lands goes back.
    const drop = (): void => {
      cancelAnimationFrame(frame);
      landing?.tx?.abort();
      landing = null;
    };

    const tick = (): void => {
      frame = 0;
      const l = landing;
      if (l == null) return;
      l.frames++;
      if (land(l) || l.frames >= FRAMES) drop();
      else frame = requestAnimationFrame(tick);
    };

    const watch = (l: Landing): void => {
      drop();
      landing = l;
      frame = requestAnimationFrame(tick);
    };

    let pressed: { key: string; from: xy.XY; paths: Edge.Lines.Line[] } | null = null;

    const onPointerDown = (e: PointerEvent): void => {
      pressed = null;
      if (e.button !== 0 || !inside(e) || !(e.target instanceof Element)) return;
      if (e.target.closest(".react-flow__handle") != null) return;
      const key = e.target.closest(".react-flow__node")?.getAttribute("data-id");
      const node = key == null ? undefined : nodes().get(key);
      if (key != null && node != null)
        pressed = { key, from: node.position, paths: lines.get() };
    };

    const onPointerUp = (): void => {
      const p = pressed;
      pressed = null;
      if (p == null) return;
      const selected = [...nodes().values()].filter((n) => n.selected === true);
      if (selected.some((n) => n.id !== p.key)) return;
      watch({
        ...p,
        probe: null,
        known: new Set(),
        last: null,
        frames: 0,
        turned: null,
        tx: null,
      });
    };

    const onDrop = (e: DragEvent): void => {
      if (!inside(e)) return;
      watch({
        key: null,
        from: null,
        probe: flow.screenToFlowPosition({ x: e.clientX, y: e.clientY }),
        known: new Set(nodes().keys()),
        paths: lines.get(),
        last: null,
        frames: 0,
        turned: null,
        tx: null,
      });
    };

    window.addEventListener("pointerdown", onPointerDown, true);
    window.addEventListener("pointerup", onPointerUp, true);
    window.addEventListener("drop", onDrop, true);
    return () => {
      drop();
      window.removeEventListener("pointerdown", onPointerDown, true);
      window.removeEventListener("pointerup", onPointerUp, true);
      window.removeEventListener("drop", onDrop, true);
    };
  }, [lines, edges, configs, flow, store, key, beginTransaction]);
};
