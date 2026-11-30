// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/edge/common/segmented/Segmented.css";

import type { schematic } from "@synnaxlabs/client";
import { Cursor } from "@synnaxlabs/lyra/cursor";
import type { Triggers } from "@synnaxlabs/lyra/triggers";
import { box, direction, xy } from "@synnaxlabs/x";
import {
  type NodesStore,
  useEqualSelector,
  useNodesStore,
  useReactFlow,
  useViewportStore,
} from "@xyflow/react";
import { type FC, Fragment, type ReactElement, useRef, useState } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import type { Base } from "@/schematic/edge/common/base";
import { Jumps } from "@/schematic/edge/common/jumps";
import type { Path as EdgePath } from "@/schematic/edge/common/path";
import {
  type Config,
  createConfigZ,
  createDefaultConfig,
} from "@/schematic/edge/common/segmented/config";
import { connector } from "@/schematic/edge/common/segmented/connector";
import { Form } from "@/schematic/edge/common/segmented/Form";
import type { Edge, Spec } from "@/schematic/edge/spec";
import { Diagram } from "@/vis/diagram";

interface CurrentlyDragging {
  segments: connector.Segment[];
  index: number;
}

export interface PathProps extends Omit<
  Base.BaseProps,
  "path" | "points" | "strokeWidth"
> {
  points: xy.XY[];
  crossings: EdgePath.Crossing[];
  strokeWidth: number;
}

const useNodeBox = (key: string): box.Box =>
  useNodesStore(
    useEqualSelector(
      ({ nodeLookup }: NodesStore) =>
        Diagram.internalNodeBox(nodeLookup.get(key) ?? null),
      box.equals,
    ),
  );

const create = (Path: FC<PathProps>): Edge => {
  const E: Edge = ({
    edgeKey,
    source,
    target,
    sourceNode,
    targetNode,
    selected = false,
    config: { segments: middleSegments, strokeColor, strokeWidth },
    onChange,
  }): ReactElement | null => {
    const resolve = Color.useResolve();
    const flow = useReactFlow();
    const zoom = useViewportStore(Diagram.selectZoom);
    const crossings = Jumps.useCrossings(edgeKey);
    const sourceBox = useNodeBox(sourceNode);
    const targetBox = useNodeBox(targetNode);
    const visualSegments = connector.build({
      source,
      target,
      sourceBox,
      targetBox,
      middleSegments,
    });

    const persistMiddle = (segs: connector.Segment[]) => {
      onChange({
        segments: connector.extractMiddle(segs, source.orientation, target.orientation),
      });
    };

    const [dragOverride, setDragOverride] = useState<connector.Segment[] | null>(null);

    const segments = dragOverride ?? visualSegments;
    const dragRef = useRef<CurrentlyDragging | null>(null);

    const computeDragged = (b: box.Box): connector.Segment[] | null => {
      const drag = dragRef.current;
      if (drag == null) return null;
      return connector.dragSegment({
        segments: drag.segments,
        index: drag.index,
        magnitude:
          box.dim(b, direction.swap(drag.segments[drag.index].direction), true) /
          flow.getZoom(),
      });
    };

    const dragStart = Cursor.useDrag({
      onStart: (_: xy.XY, __: Triggers.Key, el: HTMLElement) => {
        dragRef.current = {
          index: Number(el.id.split("-")[1]),
          segments: [...segments],
        };
      },
      onMove: (b: box.Box) => {
        const next = computeDragged(b);
        if (next != null) setDragOverride(next);
      },
      // The final segments are computed from the release box rather than read
      // back from state: the last move and the end run in one task, so state
      // written by the move cannot re-render before the end handler reads it.
      onEnd: (b: box.Box) => {
        const final = computeDragged(b);
        dragRef.current = null;
        if (final == null) return;
        persistMiddle(final);
        setDragOverride(null);
      },
    });

    const points = connector.segmentsToPoints(source.position, segments, zoom, true);

    if (segments.length === 0) return null;

    return (
      <>
        <Path
          points={points}
          crossings={crossings}
          color={resolve(strokeColor)}
          strokeWidth={strokeWidth}
        />
        {selected &&
          calcMidPoints(points).map((p, i) => {
            const dir = segments[i].direction;
            const swapped = direction.swap(dir);
            const dim = direction.dimension(dir);
            const swappedDim = direction.dimension(swapped);
            const dims = { [dim]: "18px", [swappedDim]: "4px" };
            const pos = {
              [dir]: p[dir] - 9,
              [swapped]: p[swapped] - 2,
            };
            return (
              <Fragment key={i}>
                <rect
                  className={CSS.BE("diagram-edge-handle", "background")}
                  fill="var(--pluto-gray-l0)"
                  stroke="var(--pluto-primary-z)"
                  {...dims}
                  {...pos}
                  rx="2px"
                  ry="2px"
                />
                <foreignObject x={p.x - 9} y={p.y - 9} width="18px" height="18px">
                  <div
                    id={`handle-${i}`}
                    className={CSS.cls(
                      CSS.BE("diagram-edge-handle", "dragger"),
                      CSS.dir(dir),
                      Cursor.DRAG_CLASS,
                    )}
                    onPointerDown={dragStart}
                  />
                </foreignObject>
              </Fragment>
            );
          })}
      </>
    );
  };
  E.displayName = `Edge(${Path.displayName ?? Path.name})`;
  return E;
};

const calcMidPoints = (points: xy.XY[]): xy.XY[] =>
  points.slice(1).map((p, i) => {
    const prev = points[i];
    return xy.construct((p.x + prev.x) / 2, (p.y + prev.y) / 2);
  });

const strokeOnly = (strokeWidth: number): number => strokeWidth;

export const createSpec = <V extends schematic.EdgeConfigType>(
  variant: V,
  name: string,
  path: FC<PathProps>,
  renderedWidth: (strokeWidth: number) => number = strokeOnly,
): Spec<V, Config<V>> => ({
  key: variant,
  name,
  configZ: createConfigZ(variant),
  Edge: create(path),
  Form,
  defaultConfig: () => createDefaultConfig(variant),
  renderedWidth,
});
