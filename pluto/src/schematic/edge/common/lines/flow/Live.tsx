// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { Badge } from "@synnaxlabs/lyra/badge";
import { type xy } from "@synnaxlabs/x";
import { EdgeLabelRenderer } from "@xyflow/react";
import { type ReactElement, useLayoutEffect, useRef, useState } from "react";

import { Channel } from "@/channel";
import type { Line } from "@/schematic/edge/common/lines/layout";
import { Flow } from "@/schematic/flow";
import { CSS } from "@/css";
import { Custom } from "@/schematic/node/common/custom";
import { Indicator } from "@/schematic/node/common/indicator";
import { bind } from "@/schematic/node/symbol/bind";
import { SymbolNode } from "@/vis/symbolNode";

// middleOf returns the point halfway along the polyline through points.
const middleOf = (points: xy.XY[]): xy.XY => {
  const lengths = points.slice(1).map((p, i) => Math.hypot(p.x - points[i].x, p.y - points[i].y));
  let left = lengths.reduce((a, b) => a + b, 0) / 2;
  for (let i = 0; i < lengths.length; i++) {
    if (left <= lengths[i]) {
      const t = lengths[i] === 0 ? 0 : left / lengths[i];
      const [a, b] = [points[i], points[i + 1]];
      return { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t };
    }
    left -= lengths[i];
  }
  return points[0];
};

export interface LiveProps {
  id: string;
  line: Line;
  config: schematic.EdgeConfig;
  ink: string;
  d: string;
  width: number;
  offset: number;
  parts: Record<string, ReactElement[]>;
}

/** A line and its bridge use the same drawing, clock and channel subscription. */
export const Live = ({
  id,
  line,
  config,
  ink,
  d,
  width,
  offset,
  parts,
}: LiveProps): ReactElement => {
  const { states, stalenessTimeout } = config;
  const channels = bind.channels(states);
  const { readings } = SymbolNode.use({
    aetherKey: `line-${line.key}`,
    sources: bind.sources(channels),
    stalenessTimeout,
  });
  const deleted = Channel.useAnyDeleted(channels);
  const values = bind.values(states, readings);
  const source = states.find((s) => s.key === Flow.RATE.key || s.key === "messages");
  const upper = source?.bounds?.upper ?? Flow.RATE.bounds.upper;
  const rate = source == null ? undefined : values.get(source.key);
  const active = values.get(Flow.ACTIVE.key);
  const flowing =
    active == null ? rate != null : Custom.matched(Flow.ACTIVE, active) === 1;
  const contents = values.get(Flow.CONTENTS.key) ?? Flow.CONTENTS.default;
  const missing =
    deleted ||
    (active != null && !Number.isFinite(active)) ||
    (rate != null && !Number.isFinite(rate)) ||
    Flow.lineTint(contents, false) == null;
  const stale = bind.stale(states, readings);
  const vacuum = line.variant === "vacuum";
  const empty = contents === 0;
  const hidden = missing || empty;
  const fraction = hidden || !flowing || upper <= 0 ? 0 : (rate ?? upper) / upper;
  const tint = missing ? 0 : (Flow.lineTint(contents, Flow.speed(fraction) !== 0) ?? 0);
  const color = ink;
  const unknown = !deleted && missing;
  const badged = deleted || unknown || stale;
  const middle = badged ? middleOf(line.points) : undefined;
  const light = `color-mix(in srgb, ${ink} 52%, var(--pluto-gray-l11))`;
  const pattern =
    line.variant === "data" ? Flow.DATA : line.tubular ? Flow.BORE : Flow.WIRE;
  const marks = useRef<SVGGElement>(null);
  const tints = useRef<SVGGElement>(null);
  const [motion] = useState(() => new Flow.Motion());
  const [fade] = useState(() => new Flow.Fade());
  const ctx = Custom.useMotionContext();
  const points = vacuum ? (line.drawn ?? line.points) : undefined;
  const path = useRef<SVGPathElement>(null);
  const length = useRef(0);
  useLayoutEffect(() => {
    if (pattern === Flow.DATA && path.current != null)
      length.current = path.current.getTotalLength();
  }, [d, pattern]);
  useLayoutEffect(
    () => () => {
      ctx?.loop.delete(motion);
      ctx?.loop.delete(fade);
    },
    [ctx, motion, fade],
  );
  useLayoutEffect(() => {
    if (tints.current == null) return;
    if (fade.update(tints.current, tint, ctx?.reduced ?? true)) ctx?.loop.add(fade);
    else ctx?.loop.delete(fade);
  }, [ctx, fade, tint, parts]);
  useLayoutEffect(() => {
    if (ctx == null) return;
    if (marks.current == null || hidden) {
      ctx.loop.delete(motion);
      motion.reset();
      return;
    }
    const track = {
      marks: marks.current,
      width,
      pattern,
      vacuum: points,
      offset,
      total: length.current,
    };
    if (motion.update(track, { fraction, stale }, ctx.reduced)) ctx.loop.add(motion);
    else ctx.loop.delete(motion);
  }, [ctx, motion, width, pattern, points, offset, d, fraction, stale, hidden]);
  const count = pattern === Flow.BORE ? 6 : 8;
  const front = pattern.front * (contents === 1 ? 0.7 : 1);
  return (
    <>
      <defs>
        {Object.entries(parts)
          .filter(([, children]) => children.length > 0)
          .map(([name, children]) => (
            <g
              key={name}
              ref={name === "tints" ? tints : undefined}
              id={`${id}-${name}`}
              color={color}
            >
              {children}
            </g>
          ))}
      </defs>
      <g
        id={`${id}-flow`}
        ref={marks}
        stroke={vacuum ? "var(--pluto-gray-l11)" : line.tubular ? light : "white"}
        fill="none"
        strokeWidth={vacuum ? 1.4 : width}
        opacity={0}
        visibility={hidden ? "hidden" : undefined}
      >
        {vacuum ? (
          <path />
        ) : (
          Array.from({ length: count }, (_, i) => (
            <path
              key={i}
              ref={i === 0 ? path : undefined}
              d={d}
              strokeOpacity={1 - (1 - front) ** (1 / count)}
            />
          ))
        )}
      </g>
      {middle != null && (
        <EdgeLabelRenderer>
          <div
            className={CSS.BE("lines", "badge")}
            style={{ transform: `translate(-50%, -50%) translate(${middle.x}px, ${middle.y}px)` }}
          >
            {deleted ? (
              <Badge.Badge>{Channel.DELETED_TEXT}</Badge.Badge>
            ) : (
              <Indicator.Badges stale={stale} unknown={unknown} />
            )}
          </div>
        </EdgeLabelRenderer>
      )}
    </>
  );
};
