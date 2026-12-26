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
import type { xy } from "@synnaxlabs/x";
import { EdgeLabelRenderer } from "@xyflow/react";
import { type ReactElement, useLayoutEffect, useRef, useState } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import type { Line } from "@/schematic/edge/common/lines/layout";
import { Path } from "@/schematic/edge/common/path";
import { tubular } from "@/schematic/edge/spec";
import { Flow } from "@/schematic/flow";
import { Lens } from "@/schematic/lens";
import { Custom } from "@/schematic/node/common/custom";
import { Indicator } from "@/schematic/node/common/indicator";
import { bind } from "@/schematic/node/symbol/bind";
import { SymbolNode } from "@/vis/symbolNode";

interface LostDataProps {
  points: xy.XY[];
  deleted: boolean;
  stale: boolean;
  unknown: boolean;
}

// LostData shows at the middle of a line why its data is lost, or nothing.
const LostData = ({
  points,
  deleted,
  stale,
  unknown,
}: LostDataProps): ReactElement | null => {
  if (!deleted && !stale && !unknown) return null;
  const { x, y } = Path.pointAt(points, Path.lengthOf(points) / 2);
  return (
    <EdgeLabelRenderer>
      <div className={CSS.BE("lines", "lost-data")} style={{ left: x, top: y }}>
        {deleted ? (
          <Badge.Badge>{Channel.DELETED_TEXT}</Badge.Badge>
        ) : (
          <Indicator.Badges stale={stale} unknown={unknown} />
        )}
      </div>
    </EdgeLabelRenderer>
  );
};

export interface LiveProps {
  id: string;
  line: Line;
  config: schematic.EdgeConfig;
  ink: string;
  /** faded is whether ink is faded, so the marks fade to match. */
  faded: boolean;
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
  faded,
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
  const binding = states.find((s) => s.key === Flow.FLOW.key || s.key === "messages");
  const channel = binding?.source?.type === "channel" ? binding.source.key : undefined;
  const { data: dataType } = Channel.useResultDataType(
    channel == null ? null : { key: channel },
  );
  const values = bind.values(states, readings);
  const flow = binding == null ? undefined : values.get(binding.key);
  const contents = values.get(Flow.CONTENTS.key) ?? Flow.CONTENTS.default;
  const missing =
    deleted ||
    (channel != null && dataType == null) ||
    (flow != null && !Number.isFinite(flow)) ||
    Flow.lineTint(contents, false) == null;
  const stale = bind.stale(states, readings);
  const { draw } = line;
  const vacuum = draw === "vacuum";
  const empty = contents === 0;
  const hidden = missing || empty;
  let fraction = 0;
  if (!hidden && flow != null) {
    const { upper } = binding?.bounds ?? Flow.FLOW.bounds;
    if (dataType != null && Flow.showsState(dataType))
      fraction = Custom.matched(Flow.ACTIVE, flow);
    else if (upper > 0) fraction = flow / upper;
  }
  const moves = Flow.speed(fraction) !== 0;
  Lens.useReport(line.key, { active: moves, lost: missing || stale });
  const tint = missing ? 0 : (Flow.lineTint(contents, moves) ?? 0);
  const light = Lens.ink("var(--pluto-gray-l11)", faded);
  let mark = Lens.ink("white", faded);
  if (vacuum) mark = light;
  else if (tubular(draw)) mark = `color-mix(in srgb, ${ink} 52%, ${light})`;
  let pattern = Flow.BORE;
  if (!tubular(draw)) pattern = draw.glyph === "circle" ? Flow.DATA : Flow.WIRE;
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
              color={ink}
            >
              {children}
            </g>
          ))}
      </defs>
      <g
        id={`${id}-flow`}
        ref={marks}
        stroke={mark}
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
      <LostData
        points={line.points}
        deleted={deleted}
        stale={stale}
        unknown={missing}
      />
    </>
  );
};
