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
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Text } from "@synnaxlabs/lyra/text";
import { isInputOrContentEditable } from "@synnaxlabs/lyra/util";
import { box, deep, xy } from "@synnaxlabs/x";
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
import type { EdgeProps } from "@/schematic/edge/spec";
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

/** Grabbed is the part of a path that starts at points[index], or the corner there. */
interface Grabbed {
  index: number;
  corner: boolean;
}

/** Picked is the part or the corner of a selected line that the arrow keys move. It
 * keeps a point on it, because its index changes when parts beside it join. */
interface Picked {
  corner: boolean;
  at: xy.XY;
}

const pick = (points: xy.XY[], { index, corner }: Grabbed): Picked => ({
  corner,
  at: corner
    ? points[index]
    : xy.scale(xy.translate(points[index], points[index + 1]), 0.5),
});

/** grabbedAt returns the part or the corner of a path nearest a pick. */
const grabbedAt = (points: xy.XY[], { corner, at }: Picked): Grabbed | null => {
  if (!corner) {
    const part = Path.nearest(points, at)?.part;
    return part == null ? null : { index: part, corner };
  }
  let index = 0;
  for (let i = 1; i < points.length - 1; i++)
    if (index === 0 || xy.distance(points[i], at) < xy.distance(points[index], at))
      index = i;
  return index === 0 ? null : { index, corner };
};

/** sameEnds reports whether two paths run between the same two points. */
const sameEnds = (a: xy.XY[], b: xy.XY[]): boolean =>
  xy.equals(a[0], b[0]) && xy.equals(a[a.length - 1], b[b.length - 1]);

/** Nudging is a series of arrow key presses. Each press moves the part from where the
 * series started, as a drag does, so parts that join on the way come apart again. */
interface Nudging extends Grabbed {
  points: xy.XY[];
  by: xy.XY;
  /** picked and bends are what the last press left. Any other change, or a symbol that
   * moves an end of the line, ends the series. */
  picked: Picked;
  bends: xy.XY[];
}

interface Dragging extends Grabbed {
  points: xy.XY[];
  /** select is true when the drag started on the body of a line that is not
   * selected. */
  select: boolean;
}

interface Slid {
  bends: xy.XY[];
  guides: Pen.Guide[];
  picked: Picked;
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
        weight={copy.look.weight}
        style={{ fontSize: copy.look.size, minWidth: Lines.spanOf(copy) }}
      />
    </div>
  );
};

/**
 * Edge selects a line and edits its shape: its parts, corners, end grips, and label
 * copies. The line layer draws the line itself.
 */
export const Edge = ({
  edgeKey,
  config,
  selected = false,
  highlighted = false,
  grips = true,
  sourceNode,
  targetNode,
  onChange,
  name,
  onNameChange,
}: EdgeProps): ReactElement | null => {
  const lines = Lines.useStore("Segmented.Edge");
  const line = Lines.useLine(edgeKey);
  const flow = useReactFlow();
  const { nodesStore, optionsStore } = useReactFlowStoreApi();
  const { editable, container, snap } = Diagram.useContext();
  const sourceHot = Lines.useHot(sourceNode);
  const targetHot = Lines.useHot(targetNode);
  const dragRef = useRef<Dragging | null>(null);
  const slideRef = useRef<Sliding | null>(null);
  const nudgingRef = useRef<Nudging | null>(null);
  const [picked, setPicked] = useState<Picked | null>(null);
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
      return {
        bends: next.slice(1, -1),
        guides: snapped.guides,
        picked: { corner: true, at: snapped.at },
      };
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
    return {
      bends: next.slice(1, -1),
      guides,
      picked: { corner: false, at: Pen.slidTo(points, index, by, stub) },
    };
  };

  /** grabbedBy returns what a press takes: the corner or the part of the handle under
   * it, or the part nearest it on the body. */
  const grabbedBy = (client: xy.XY, el: Element): Grabbed | null => {
    if (line == null) return null;
    const corner = el.getAttribute(CORNER_ATTRIBUTE);
    const index =
      corner ??
      el.getAttribute(PART_ATTRIBUTE) ??
      Path.nearest(line.points, flow.screenToFlowPosition(client))?.part;
    return index == null ? null : { index: Number(index), corner: corner != null };
  };

  const dragStart = Cursor.useDrag({
    onStart: (start: xy.XY, el: HTMLElement) => {
      const grabbed = grabbedBy(start, el);
      if (line == null || grabbed == null) return;
      // The handles draw only on a selected line.
      dragRef.current = { ...grabbed, points: line.points, select: !selected };
    },
    onMove: (b: box.Box) => {
      const next = move(b);
      if (next == null) return;
      lines.drag(edgeKey, next.bends);
      lines.setGuides(next.guides);
      setPicked(next.picked);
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
      setPicked(next.picked);
      lines.release(edgeKey);
      // A selected line draws in another layer, which would drop the pointer, so the
      // drag selects the line only on release.
      if (select) optionsStore.getState().addSelectedEdges([edgeKey]);
    },
  });

  const nudge = (direction: xy.XY, shift: boolean): void => {
    if (line == null || picked == null) return;
    const { bends = [] } = config;
    const { stub } = Route.DEFAULT_OPTIONS;
    let from = nudgingRef.current;
    if (
      from == null ||
      from.picked !== picked ||
      !deep.equal(from.bends, bends) ||
      !sameEnds(from.points, line.points)
    ) {
      const grabbed = grabbedAt(line.points, picked);
      if (grabbed == null) return;
      from = { ...grabbed, points: line.points, by: xy.ZERO, picked, bends };
    }
    const { points, index, corner } = from;
    const { disabled } = snap;
    const at = xy.translate(points[index], from.by);
    const by = xy.translate(
      from.by,
      Diagram.snap.step({ disabled, at, direction, shift }),
    );
    const next = Pen.nudge(points, { index, corner, by, stub });
    // A part does not move along itself, and stops where the path has no more room.
    if (next == null || deep.equal(next, line.points)) return;
    const n = xy.normal(xy.sub(points[index + 1], points[index]));
    const change = {
      picked: {
        corner,
        at: corner
          ? xy.translate(points[index], by)
          : Pen.slidTo(points, index, xy.dot(by, n), stub),
      },
      bends: next.slice(1, -1),
    };
    nudgingRef.current = { ...from, ...change, by };
    setPicked(change.picked);
    onChange({ bends: change.bends, segments: [] });
  };
  const nudgeRef = useSyncedRef(nudge);
  const canNudge = editable && selected && grips && picked != null;
  useEffect(() => {
    if (!canNudge || container == null) return;
    const handleKeyDown = (e: KeyboardEvent): void => {
      const direction = Diagram.snap.arrowOf(e.key);
      if (direction == null || e.altKey || e.ctrlKey || e.metaKey) return;
      if (isInputOrContentEditable(e)) return;
      e.preventDefault();
      nudgeRef.current(direction, e.shiftKey);
    };
    container.addEventListener("keydown", handleKeyDown);
    return () => container.removeEventListener("keydown", handleKeyDown);
  }, [canNudge, container, nudgeRef]);
  useEffect(() => {
    if (!selected) return;
    return () => setPicked(null);
  }, [selected]);

  if (line == null || line.points.length < 2) return null;
  const { points } = line;
  // A press picks what the arrow keys move, and a drag moves it.
  const handleGrab = (e: PointerEvent): void => {
    if (e.button !== 0) return;
    const grabbed = grabbedBy(xy.construct(e), e.currentTarget);
    if (grabbed != null) setPicked(pick(points, grabbed));
    dragStart(e);
  };
  // A drag on the body slides the part under the pointer. A press that stays still is a
  // click, and an ⌥-press draws a branch through the pen.
  const handleBodyPointerDown = (e: PointerEvent<SVGGElement>): void => {
    if (e.shiftKey || e.metaKey || e.ctrlKey || e.altKey) return;
    handleGrab(e);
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
          Diagram.ZOOM_CLASS,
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
            style={{ fontSize: copy.look.size, fontWeight: copy.look.weight }}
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
      {selected && grips && (
        <>
          <Grips
            points={points}
            picked={picked == null ? null : grabbedAt(points, picked)}
            onGrab={handleGrab}
            onCornerDoubleClick={handleCornerDoubleClick}
          />
          <Ends
            edgeKey={edgeKey}
            points={points}
            sourceNode={sourceNode}
            targetNode={targetNode}
          />
        </>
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
  picked: Grabbed | null;
  onGrab: (e: PointerEvent) => void;
  onCornerDoubleClick: (e: MouseEvent, corner: number) => void;
}

/** Grips draws a handle on each part and corner of a selected line, at one size on
 * screen at every zoom. The handle of the picked one is filled. */
const Grips = ({
  points,
  picked,
  onGrab,
  onCornerDoubleClick,
}: GripsProps): ReactElement => {
  const k = 1 / useViewportStore(Diagram.selectZoom);
  const handle = HANDLE * k;
  const corner = CORNER * k;
  const fillOf = (index: number, corner: boolean): string =>
    picked?.index === index && picked.corner === corner
      ? "var(--pluto-primary-z)"
      : "var(--pluto-gray-l0)";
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
              fill={fillOf(i, false)}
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
                onPointerDown={onGrab}
              />
            </foreignObject>
          </Fragment>
        );
      })}
      {points.slice(1, -1).map((p, i) => (
        <Fragment key={`corner-${i}`}>
          <rect
            className={CSS.BE("diagram-edge-handle", "background")}
            fill={fillOf(i + 1, true)}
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
              onPointerDown={onGrab}
              onDoubleClick={(e) => onCornerDoubleClick(e, i + 1)}
            />
          </foreignObject>
        </Fragment>
      ))}
    </>
  );
};
