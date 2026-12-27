// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import type { schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import { box, location, scale, xy } from "@synnaxlabs/x";
import { useRef } from "react";

import { SIDE_ICONS } from "@/feature/schematic/symbol/edit/HandleInspector";
import { CSS } from "@/platform/css";

export interface HandleProps {
  handle: schematic.symbol.Handle;
  selectedHandle: string | undefined;
  svg: SVGSVGElement;
  onSelect: (handleKey: string) => void;
  onDrag: (handleKey: string, position: xy.XY) => void;
}

const Handle = ({ handle, selectedHandle, svg, onSelect, onDrag }: HandleProps) => {
  const pos = xy.scale(handle.position, 100);
  const isSelected = selectedHandle === handle.key;
  const positionRef = useRef(handle.position);
  const onPointerDown = Cursor.useDrag({
    onStart: () => (positionRef.current = handle.position),
    onMove: (b) => {
      const box1 = box.construct(xy.ZERO, box.dims(box.construct(svg)));
      const box2 = box.reRoot(box.DECIMAL, location.TOP_LEFT);
      const nextPos = scale.XY.scale(box1)
        .scale(box2)
        .translate(positionRef.current)
        .clamp(box2)
        .pos(xy.construct(box.signedDims(b)));
      onDrag(handle.key, nextPos);
    },
  });

  const Side = SIDE_ICONS[handle.orientation];
  const style = { left: `${pos.x}%`, top: `${pos.y}%` };

  return (
    <div
      key={handle.key}
      onPointerDown={onPointerDown}
      className={CSS.cls(
        CSS.BE("schematic", "handle", "preview"),
        CSS.B("schematic-handle"),
        isSelected && CSS.M("selected"),
        Cursor.DRAG_CLASS,
      )}
      style={style}
      data-orientation={handle.orientation}
      onMouseDown={(e) => {
        e.stopPropagation();
        onSelect(handle.key);
      }}
    >
      <div className={CSS.BE("schematic", "handle", "dot")} />
      <Side className={CSS.BE("schematic", "handle", "arrow")} />
    </div>
  );
};

export interface HandleOverlayProps {
  handles: schematic.symbol.Handle[];
  selectedHandle: string | undefined;
  /** The mounted symbol SVG, or null before it mounts. */
  svg: SVGSVGElement | null;
  onSelect: (handleKey: string) => void;
  onDrag: (handleKey: string, position: xy.XY) => void;
}

export const HandleOverlay = ({
  handles,
  selectedHandle,
  svg,
  onSelect,
  onDrag,
}: HandleOverlayProps) => {
  if (svg == null) return null;
  return handles.map((handle) => (
    <Handle
      key={handle.key}
      handle={handle}
      selectedHandle={selectedHandle}
      svg={svg}
      onSelect={onSelect}
      onDrag={onDrag}
    />
  ));
};
