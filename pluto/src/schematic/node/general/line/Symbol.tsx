// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { box, xy } from "@synnaxlabs/x";
import { useReactFlowStoreApi } from "@xyflow/react";
import { type ReactElement, useRef, useState } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { Grid } from "@/schematic/node/common/grid";
import { Primitive } from "@/schematic/node/general/line/primitive";
import type { NodeProps } from "@/schematic/node/spec";
import { Diagram } from "@/vis/diagram";

// Absolute endpoints when the drag began, and which one is moving.
interface Drag {
  index: number;
  points: xy.XY[];
}

// Snaps to horizontal or vertical, whichever is closer.
const snap = (p: xy.XY, to: xy.XY): xy.XY =>
  Math.abs(p.x - to.x) >= Math.abs(p.y - to.y) ? { ...p, y: to.y } : { ...p, x: to.x };

export const Symbol = ({
  nodeKey,
  onConfigChange,
  selected,
  draggable,
  position = xy.ZERO,
  config: { strokeColor, start, end, strokeWidth },
}: NodeProps<schematic.LineNodeConfig>): ReactElement => {
  const resolve = Color.useResolve();
  const { optionsStore, viewportStore } = useReactFlowStoreApi();
  const dragRef = useRef<Drag | null>(null);
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const points = [start, end];

  const startDrag = Cursor.useDrag({
    onStart: (_, el) => {
      setAnchor(el);
      dragRef.current = {
        index: Number(el.dataset.index),
        points: points.map((p) => xy.translate(position, p)),
      };
    },
    onMove: (b, e) => {
      const drag = dragRef.current;
      if (drag == null) return;
      const zoom = viewportStore.getState().transform[2];
      const { signedWidth, signedHeight } = box.signedDims(b);
      const fixed = drag.points[1 - drag.index];
      let moved = xy.translate(drag.points[drag.index], {
        x: signedWidth / zoom,
        y: signedHeight / zoom,
      });
      if (e.shiftKey) moved = snap(moved, fixed);
      const next = drag.points.with(drag.index, moved);
      const origin = xy.round(box.topLeft(box.construct(next[0], next[1])));
      // Position is not config, so it takes react-flow's change pipeline like a drag.
      optionsStore
        .getState()
        .emitNodeChanges([{ type: "position", id: nodeKey, position: origin }]);
      const rel = next.map((p) => xy.round(xy.sub(p, origin)));
      onConfigChange({ start: rel[0], end: rel[1] });
    },
    onEnd: () => {
      dragRef.current = null;
      setAnchor(null);
    },
  });

  return (
    <>
      <Primitive.Line
        className={CSS.cls(Grid.DRAG_HANDLE_CLASS, Diagram.ZOOM_CLASS)}
        strokeColor={resolve(strokeColor)}
        start={start}
        end={end}
        strokeWidth={strokeWidth}
      />
      {selected &&
        draggable !== false &&
        points.map((p, i) => (
          <div
            key={i}
            data-index={i}
            className={CSS.cls(
              "nodrag",
              Cursor.DRAG_CLASS,
              CSS.BE("line", "end"),
              Diagram.LIVE_ZOOM_CLASS,
            )}
            style={{ left: p.x, top: p.y }}
            onPointerDown={startDrag}
          />
        ))}
      {anchor != null && selected && draggable !== false && (
        <Grid.Readout
          anchor={anchor}
          label={Grid.resizeLabel({ label: "Length", value: xy.distance(start, end) })}
        />
      )}
    </>
  );
};

/**
 * Renders the line in the symbol list and in a thumbnail, with its colors resolved for
 * the theme.
 */
export const Preview = ({
  strokeColor,
  start: _start,
  end: _end,
  ...rest
}: schematic.LineNodeConfig): ReactElement => {
  const resolve = Color.useResolve();
  return <Primitive.Line {...rest} strokeColor={resolve(strokeColor)} />;
};
