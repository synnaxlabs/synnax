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
import { Text } from "@synnaxlabs/lyra/text";
import { box, xy } from "@synnaxlabs/x";
import {
  BaseEdge,
  EdgeLabelRenderer,
  useReactFlow,
  useReactFlowStoreApi,
  useViewportStore,
} from "@xyflow/react";
import {
  Fragment,
  type MouseEvent,
  type PointerEvent,
  type ReactElement,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";

import { CSS } from "@/css";
import { Lines } from "@/schematic/edge/common/lines";
import { Path } from "@/schematic/edge/common/path";
import { Pen } from "@/schematic/edge/common/pen";
import { Route } from "@/schematic/edge/common/route";
import {
  type Config,
  createConfigZ,
  createDefaultConfig,
} from "@/schematic/edge/common/segmented/config";
import { Form } from "@/schematic/edge/common/segmented/Form";
import type { Draw, Edge, Spec } from "@/schematic/edge/spec";
import { Label } from "@/schematic/node/common/label";
import { Diagram } from "@/vis/diagram";

/** ZONE is the press zone of a line, from its width. Segmented.css keeps the zone at
 * least the size of the tee grip, so near a junction the grip takes the press, not the
 * zone of a line that crosses there. */
const ZONE = CSS.variable("diagram-edge-zone");

/** SET_BACK is how far, in screen pixels, the end grip of a line at a tee sits back
 * from the tee, so the tee's own grip shows beside it. */
const SET_BACK = 16;

/** PULL is how far, in screen pixels, a dragged part snaps onto a target. */
const PULL = 8;

/** SPECK is the widest step, in diagram units, that a drag never leaves in a line. */
const SPECK = 1;

/** SHORT is the length, in screen pixels, under which a part gets no handle. */
const SHORT = 6;

/** HANDLE is the length, in screen pixels, of a part's handle. */
const HANDLE = 18;

/** CORNER is the size, in screen pixels, of a corner's handle. */
const CORNER = 8;

/** HALO is how far the halo of a line under the cursor reaches past each side. */
const HALO = 4;

interface Dragging {
  points: xy.XY[];
  index: number;
  /** corner is true when the drag moves points[index], not the part after it. */
  corner: boolean;
  /** select is true when the drag started on the body of a line that is not
   * selected. */
  select: boolean;
}

interface Slid {
  bends: xy.XY[];
  guides: Pen.Guide[];
}

/** cursorOf is the resize cursor that moves a part from a to b sideways. */
const cursorOf = (a: xy.XY, b: xy.XY): string => {
  const d = Pen.heading(a, b);
  if (d.y === 0) return "ns";
  if (d.x === 0) return "ew";
  return d.x === d.y ? "nesw" : "nwse";
};

/** CORNER_ATTRIBUTE holds the index of the corner a corner handle moves. */
export const CORNER_ATTRIBUTE = "data-corner";

/** END_ATTRIBUTE holds which end of a pipe an end grip moves: source or target. */
export const END_ATTRIBUTE = "data-end";

/** PIPE_ATTRIBUTE holds the key of the pipe an end grip belongs to. */
export const PIPE_ATTRIBUTE = "data-pipe";

/** PART_ATTRIBUTE holds the index of the part a part handle slides. */
export const PART_ATTRIBUTE = "data-part";

/** LABEL_ATTRIBUTE holds which drawn copy of its line's label a label is. */
export const LABEL_ATTRIBUTE = "data-label";

interface Sliding {
  points: xy.XY[];
  /** index is the stored index of the copy, or -1 for the copy the layout placed. */
  index: number;
  /** from is the flow position of the press. */
  from: xy.XY;
  /** offset is how far along the line the copy sits from the press. */
  offset: number;
}

interface LabelFieldProps {
  copy: Lines.Label;
  text: string;
  onChange: (text: string) => void;
  /** onDone runs when the edit commits or cancels. */
  onDone: () => void;
}

/** LabelField edits the text of a label in place, over the copy a person double
 * clicked. */
const LabelField = ({
  copy,
  text,
  onChange,
  onDone,
}: LabelFieldProps): ReactElement => {
  const id = useId();
  useEffect(() => {
    Text.asyncEdit(id).catch(console.error).finally(onDone);
  }, []);
  return (
    <div
      className={CSS.cls(CSS.BE("diagram-edge", "label-field"), "nodrag", "nopan")}
      style={{ left: copy.at.x, top: copy.at.y, rotate: `${copy.angle}deg` }}
    >
      <Text.Editable
        id={id}
        className={CSS.BE("diagram-edge", "label-text")}
        value={text}
        onChange={onChange}
        allowEmpty
        allowDoubleClick={false}
        outline={false}
        style={{ fontSize: copy.size, minWidth: Lines.spanOf(copy) }}
      />
    </div>
  );
};

/**
 * Edge selects a line and edits its shape: its parts, corners, end grips, and label
 * copies. The line layer draws the line itself.
 */
const Edge: Edge = ({
  edgeKey,
  config,
  selected = false,
  highlighted = false,
  sourceNode,
  targetNode,
  onChange,
  name,
  onNameChange,
}): ReactElement | null => {
  const lines = Lines.useStore("Segmented.Edge");
  const line = Lines.useLine(edgeKey);
  const flow = useReactFlow();
  const { nodesStore, optionsStore } = useReactFlowStoreApi();
  const { editable } = Diagram.useContext();
  const sourceHot = Lines.useHot(sourceNode);
  const targetHot = Lines.useHot(targetNode);
  const dragRef = useRef<Dragging | null>(null);
  const slideRef = useRef<Sliding | null>(null);
  const [editing, setEditing] = useState<number | null>(null);
  const label = "label" in config ? config.label : null;

  const slid = (b: box.Box): schematic.EdgeLabelPosition[] | null => {
    const slide = slideRef.current;
    if (slide == null || label == null) return null;
    const zoom = flow.getZoom();
    const cursor = xy.translate(slide.from, {
      x: box.dim(b, "x", true) / zoom,
      y: box.dim(b, "y", true) / zoom,
    });
    const along = Math.min(
      Math.max(Lines.alongOf(slide.points, cursor) + slide.offset, 0),
      1,
    );
    // A copy dragged across its line moves to the other side.
    const moved = { along, below: Lines.belowOf(slide.points, cursor) };
    if (slide.index < 0) return [moved];
    return label.positions.map((p, i) => (i === slide.index ? moved : p));
  };

  const slideStart = Cursor.useDrag({
    onStart: (start: xy.XY, el: HTMLElement) => {
      const copy = line?.labels[Number(el.getAttribute(LABEL_ATTRIBUTE))];
      if (line == null || copy == null) return;
      const from = flow.screenToFlowPosition(start);
      slideRef.current = {
        points: line.points,
        index: copy.index,
        from,
        offset: copy.along - Lines.alongOf(line.points, from),
      };
    },
    onMove: (b: box.Box) => {
      const positions = slid(b);
      if (positions != null) lines.slide(edgeKey, positions);
    },
    onEnd: (b: box.Box) => {
      const positions = slid(b);
      slideRef.current = null;
      if (positions != null && label != null)
        onChange({ label: { ...label, positions } });
      lines.release(edgeKey);
    },
  });

  const targetsOf = (points: xy.XY[], width: number): Pen.Targets =>
    Pen.collect({
      lines: lines.get(),
      nodes: nodesStore.getState().nodeLookup.values(),
      skip: edgeKey,
      points,
      width,
      gap: Route.DEFAULT_OPTIONS.gap,
    });

  const move = (b: box.Box): Slid | null => {
    const drag = dragRef.current;
    if (drag == null || line == null) return null;
    const { points, index } = drag;
    const zoom = flow.getZoom();
    const moved = { x: box.dim(b, "x", true) / zoom, y: box.dim(b, "y", true) / zoom };
    const { stub } = Route.DEFAULT_OPTIONS;
    const a = points[index];
    if (drag.corner) {
      const to = xy.translate(a, moved);
      // Ends never join: the line would then leave its handle sideways.
      const joined = [index - 1, index + 1]
        .filter((j) => j > 0 && j < points.length - 1)
        .map((j) => points[j])
        .find((p) => xy.distance(p, to) < PULL / zoom);
      const snapped =
        joined != null
          ? { at: joined, guides: [] }
          : Pen.snap(
              to,
              targetsOf(
                points.filter((_, j) => Math.abs(j - index) > 1),
                line.width,
              ),
              PULL / zoom,
            );
      const next = Pen.straighten(
        Pen.corner(points, index, xy.sub(snapped.at, a), stub),
        { reach: SPECK, stub },
      );
      return { bends: next.slice(1, -1), guides: snapped.guides };
    }
    const n = xy.normal(xy.sub(points[index + 1], a));
    let by = moved.x * n.x + moved.y * n.y;
    let guides: Pen.Guide[] = [];
    const across = Math.abs(n.x) < 1e-9 ? "y" : Math.abs(n.y) < 1e-9 ? "x" : null;
    if (across != null) {
      const targets = targetsOf(
        points.filter((_, j) => j !== index && j !== index + 1),
        line.width,
      );
      const mid = xy.translate(
        xy.scale(xy.translate(a, points[index + 1]), 0.5),
        xy.scale(n, by),
      );
      const snapped = Pen.snap(
        mid,
        across === "y" ? { x: [], y: targets.y } : { x: targets.x, y: [] },
        PULL / zoom,
      );
      by = (snapped.at[across] - a[across]) * n[across];
      guides = snapped.guides;
      // A 45° part has no targets, so it snaps only to close a part beside it.
    } else by = Pen.close(points, index, by, PULL / zoom);
    const next = Pen.straighten(Pen.slide(points, index, by, stub), {
      reach: SPECK,
      stub,
    });
    return { bends: next.slice(1, -1), guides };
  };

  const dragStart = Cursor.useDrag({
    onStart: (start: xy.XY, el: HTMLElement) => {
      if (line == null) return;
      const corner = el.getAttribute(CORNER_ATTRIBUTE);
      const part = el.getAttribute(PART_ATTRIBUTE);
      // A press on the body slides the part nearest it.
      const index =
        corner ??
        part ??
        Path.nearest(line.points, flow.screenToFlowPosition(start))?.part;
      if (index == null) return;
      dragRef.current = {
        index: Number(index),
        points: line.points,
        corner: corner != null,
        select: corner == null && part == null && !selected,
      };
    },
    onMove: (b: box.Box) => {
      const next = move(b);
      if (next == null) return;
      lines.drag(edgeKey, next.bends);
      lines.setGuides(next.guides);
    },
    // The final corners come from the release box, not from state: the last move and
    // the end run in one task, so the move's state has not rendered yet.
    onEnd: (b: box.Box) => {
      const next = move(b);
      const select = dragRef.current?.select === true;
      dragRef.current = null;
      lines.setGuides([]);
      if (next == null) return;
      onChange({ bends: next.bends, segments: [] });
      lines.release(edgeKey);
      // A selected line draws in another layer, which would drop the pointer, so the
      // drag selects the line only on release.
      if (select) optionsStore.getState().addSelectedEdges([edgeKey]);
    },
  });

  if (line == null || line.points.length < 2) return null;
  const { points } = line;
  // A drag on the body slides the part under the pointer. A press that stays still is a
  // click, and an ⌥-press draws a branch through the pen.
  const handleBodyPointerDown = (e: PointerEvent<SVGGElement>): void => {
    if (e.shiftKey || e.metaKey || e.ctrlKey || e.altKey) return;
    dragStart(e);
  };
  const handleCornerDoubleClick = (e: MouseEvent, i: number): void => {
    e.stopPropagation();
    const toggled = Pen.toggleCorner(points, i, Route.DEFAULT_OPTIONS.stub);
    if (toggled != null) onChange({ bends: toggled.points.slice(1, -1), segments: [] });
  };
  return (
    <>
      <g
        className={CSS.cls(
          CSS.BE("diagram-edge", "body"),
          editable && Cursor.DRAG_CLASS,
        )}
        style={{ [ZONE]: `${line.width + 4}px` }}
        onPointerDown={editable ? handleBodyPointerDown : undefined}
      >
        <BaseEdge
          path={Path.rounded(points, Lines.cornerRadius(line.width))}
          className={CSS.cls(
            CSS.BE("diagram-edge", "band"),
            (sourceHot || targetHot) && CSS.BEM("diagram-edge", "band", "follows"),
            highlighted && CSS.BEM("diagram-edge", "band", "highlighted"),
          )}
          style={{ strokeWidth: line.width + 2 * HALO }}
          interactionWidth={line.width + 4}
        />
      </g>
      {editable &&
        line.labels.map((copy, i) => (
          <text
            key={i}
            x={copy.at.x}
            y={copy.at.y}
            transform={
              copy.angle === 0
                ? undefined
                : `rotate(${copy.angle} ${copy.at.x} ${copy.at.y})`
            }
            style={{ fontSize: copy.size }}
            className={CSS.cls(CSS.BE("diagram-edge", "label"), Cursor.DRAG_CLASS)}
            {...{ [LABEL_ATTRIBUTE]: i }}
            onPointerDown={slideStart}
            onDoubleClick={(e) => {
              e.stopPropagation();
              setEditing(i);
            }}
          >
            {copy.text}
          </text>
        ))}
      {editing != null && label != null && line.labels[editing] != null && (
        <EdgeLabelRenderer>
          <LabelField
            copy={line.labels[editing]}
            text={Label.drawnText(label, name)}
            onChange={(text) =>
              Label.writeText(label, text, { onChange, onNameChange })
            }
            onDone={() => setEditing(null)}
          />
        </EdgeLabelRenderer>
      )}
      {selected && (
        <Grips
          points={points}
          onDragStart={dragStart}
          onCornerDoubleClick={handleCornerDoubleClick}
        />
      )}
      {selected && (
        <Ends
          edgeKey={edgeKey}
          points={points}
          sourceNode={sourceNode}
          targetNode={targetNode}
        />
      )}
    </>
  );
};

interface EndsProps {
  edgeKey: string;
  points: xy.XY[];
  sourceNode: string;
  targetNode: string;
}

/** Ends draws the end grips of a selected line. A grip at a tee or a line part sits
 * SET_BACK back along the line, at most half its first part. */
const Ends = ({ edgeKey, points, sourceNode, targetNode }: EndsProps): ReactElement => {
  const k = 1 / useViewportStore(Diagram.selectZoom);
  const atTee = {
    source: Lines.useMeet(sourceNode) != null,
    target: Lines.useMeet(targetNode) != null,
  };
  return (
    <EdgeLabelRenderer>
      {(
        [
          ["source", points],
          ["target", points.toReversed()],
        ] as const
      ).map(([end, [p, next]]) => {
        const at = atTee[end]
          ? Path.pointAt([p, next], Math.min(SET_BACK * k, xy.distance(p, next) / 2))
          : p;
        return (
          <div
            key={end}
            className={CSS.cls(CSS.BE("diagram-edge", "end"), Diagram.LIVE_ZOOM_CLASS)}
            {...{ [END_ATTRIBUTE]: end, [PIPE_ATTRIBUTE]: edgeKey }}
            style={{ left: at.x, top: at.y }}
          />
        );
      })}
    </EdgeLabelRenderer>
  );
};

interface GripsProps {
  points: xy.XY[];
  onDragStart: Cursor.UseDragStart;
  onCornerDoubleClick: (e: MouseEvent, corner: number) => void;
}

/** Grips draws a handle on each part and corner of a selected line, at one size on
 * screen at every zoom. */
const Grips = ({
  points,
  onDragStart,
  onCornerDoubleClick,
}: GripsProps): ReactElement => {
  const k = 1 / useViewportStore(Diagram.selectZoom);
  const handle = HANDLE * k;
  const corner = CORNER * k;
  return (
    <>
      {points.slice(1).map((b, i) => {
        const a = points[i];
        if (xy.distance(a, b) < SHORT * k) return null;
        const p = xy.scale(xy.translate(a, b), 0.5);
        const deg = (Math.atan2(b.y - a.y, b.x - a.x) * 180) / Math.PI;
        return (
          <Fragment key={i}>
            <rect
              className={CSS.BE("diagram-edge-handle", "background")}
              fill="var(--pluto-gray-l0)"
              stroke="var(--pluto-primary-z)"
              strokeWidth={k}
              x={p.x - handle / 2}
              y={p.y - 2 * k}
              width={handle}
              height={4 * k}
              rx={2 * k}
              ry={2 * k}
              transform={`rotate(${deg} ${p.x} ${p.y})`}
            />
            <foreignObject
              x={p.x - handle / 2}
              y={p.y - handle / 2}
              width={handle}
              height={handle}
            >
              <div
                {...{ [PART_ATTRIBUTE]: i }}
                className={CSS.cls(
                  CSS.BE("diagram-edge-handle", "dragger"),
                  CSS.BEM("diagram-edge-handle", "dragger", cursorOf(a, b)),
                  Cursor.DRAG_CLASS,
                )}
                onPointerDown={onDragStart}
              />
            </foreignObject>
          </Fragment>
        );
      })}
      {points.slice(1, -1).map((p, i) => (
        <Fragment key={`corner-${i}`}>
          <rect
            className={CSS.BE("diagram-edge-handle", "background")}
            fill="var(--pluto-gray-l0)"
            stroke="var(--pluto-primary-z)"
            strokeWidth={k}
            x={p.x - corner / 2}
            y={p.y - corner / 2}
            width={corner}
            height={corner}
            rx={2 * k}
            ry={2 * k}
          />
          <foreignObject
            x={p.x - handle / 2}
            y={p.y - handle / 2}
            width={handle}
            height={handle}
          >
            <div
              {...{ [CORNER_ATTRIBUTE]: i + 1 }}
              className={CSS.cls(
                CSS.BE("diagram-edge-handle", "dragger"),
                CSS.BEM("diagram-edge-handle", "dragger", "move"),
                Cursor.DRAG_CLASS,
              )}
              onPointerDown={onDragStart}
              onDoubleClick={(e) => onCornerDoubleClick(e, i + 1)}
            />
          </foreignObject>
        </Fragment>
      ))}
    </>
  );
};

const strokeOnly = (strokeWidth: number): number => strokeWidth;

export const createSpec = <V extends schematic.EdgeConfigType>(
  variant: V,
  name: string,
  draw: Draw,
  renderedWidth: (strokeWidth: number) => number = strokeOnly,
): Spec<V, Config<V>> => ({
  key: variant,
  name,
  configZ: createConfigZ(variant),
  Edge,
  draw,
  Form,
  defaultConfig: () => createDefaultConfig(variant),
  renderedWidth,
});
