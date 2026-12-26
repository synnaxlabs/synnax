// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";
import { useOptionsStore, useReactFlow } from "@xyflow/react";
import { useEffect } from "react";

import { Edge } from "@/schematic/edge";
import { Lens } from "@/schematic/lens";
import { Diagram } from "@/vis/diagram";

/** SLOP is how far from a line, in pixels on the screen, the pointer still points at
 * it. */
const SLOP = 4;

/**
 * LineHover tells the lens which line is under the pointer. A line takes no pointer in
 * view mode, so a drag on it pans the canvas, and this finds the line by position.
 * Render it inside the diagram.
 */
export const LineHover = (): null => {
  const flow = useReactFlow();
  const lines = Edge.Lines.useStore("Schematic.LineHover");
  const domNode = useOptionsStore((s) => s.domNode);
  const hover = Lens.useHover();

  useEffect(() => {
    if (domNode == null) return;
    const lineAt = (e: PointerEvent): string | null => {
      const p = flow.screenToFlowPosition({ x: e.clientX, y: e.clientY });
      const slop = SLOP / flow.getZoom();
      let near = Infinity;
      let found: string | null = null;
      for (const { key, points, width } of lines.get()) {
        const at = Edge.Path.nearest(points, p)?.at;
        if (at == null) continue;
        const d = xy.distance(p, Edge.Path.pointAt(points, at));
        if (d > width / 2 + slop || d >= near) continue;
        near = d;
        found = key;
      }
      return found;
    };
    const handleMove = (e: PointerEvent): void => {
      // A symbol reports its own hover. A held button pans.
      if (e.buttons !== 0 || !(e.target instanceof Element)) return;
      if (e.target.closest(Diagram.ITEM_SELECTOR) != null) return;
      hover(lineAt(e));
    };
    const handleLeave = (): void => hover(null);
    domNode.addEventListener("pointermove", handleMove);
    domNode.addEventListener("pointerleave", handleLeave);
    return () => {
      domNode.removeEventListener("pointermove", handleMove);
      domNode.removeEventListener("pointerleave", handleLeave);
      hover(null);
    };
  }, [domNode, flow, lines, hover]);
  return null;
};
