// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";
import { EdgeLabelRenderer } from "@xyflow/react";
import { type ReactElement, useEffect, useState, useSyncExternalStore } from "react";

import { CSS } from "@/css";
import { Edge } from "@/schematic/edge";
import { Node } from "@/schematic/node";
import { Diagram } from "@/vis/diagram";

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
export const Tee = ({ nodeKey }: { nodeKey: string }): ReactElement => {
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
        Diagram.LIVE_ZOOM_CLASS,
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
export const FormingTees = (): ReactElement | null => {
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
            Diagram.LIVE_ZOOM_CLASS,
            CSS.BM("tee", "forming"),
          )}
          style={{ left: at.x, top: at.y }}
        />
      ))}
    </EdgeLabelRenderer>
  );
};
