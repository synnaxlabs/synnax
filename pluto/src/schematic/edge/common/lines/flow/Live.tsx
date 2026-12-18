// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { type ReactElement, useLayoutEffect, useRef, useState } from "react";

import { Channel } from "@/channel";
import type { Line } from "@/schematic/edge/common/lines/layout";
import { Flow } from "@/schematic/flow";
import { Custom } from "@/schematic/node/common/custom";
import { bind } from "@/schematic/node/symbol/bind";
import { SymbolNode } from "@/vis/symbolNode";

const TINT = [0, 0.1, 0.3, 0.2];
const WALL = "var(--pluto-gray-l7)";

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
  const { states, stalenessTimeout, glow } = config;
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
    TINT[contents] == null;
  const stale = bind.stale(states, readings);
  const vacuum = line.variant === "vacuum";
  const empty = contents === 0;
  const fraction =
    missing || empty || !flowing || upper <= 0 ? 0 : (rate ?? upper) / upper;
  const muted =
    missing || (empty && line.variant === "capillary") || (!line.tubular && rate === 0);
  const color = muted ? WALL : ink;
  const light = `color-mix(in srgb, ${ink} 52%, var(--pluto-gray-l11))`;
  const pattern =
    line.variant === "data" ? Flow.DATA : line.tubular ? Flow.BORE : Flow.WIRE;
  const marks = useRef<SVGGElement>(null);
  const halo = useRef<SVGPathElement>(null);
  const [motion] = useState(() => new Flow.Motion());
  const ctx = Custom.useMotionContext();
  const points = vacuum ? (line.drawn ?? line.points) : undefined;
  const path = useRef<SVGPathElement>(null);
  const length = useRef(0);
  useLayoutEffect(() => {
    if (pattern === Flow.DATA && path.current != null)
      length.current = path.current.getTotalLength();
  }, [d, pattern]);
  useLayoutEffect(() => () => ctx?.loop.delete(motion), [ctx, motion]);
  useLayoutEffect(() => {
    if (ctx == null) return;
    if (marks.current == null || halo.current == null || missing || empty) {
      ctx.loop.delete(motion);
      motion.reset();
      return;
    }
    const track = {
      marks: marks.current,
      glow: halo.current,
      width,
      pattern,
      vacuum: points,
      offset,
      total: length.current,
    };
    if (motion.update(track, { fraction, stale, glow }, ctx.reduced))
      ctx.loop.add(motion);
    else ctx.loop.delete(motion);
  }, [
    ctx,
    motion,
    width,
    pattern,
    points,
    offset,
    d,
    fraction,
    stale,
    glow,
    missing,
    empty,
  ]);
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
              id={`${id}-${name}`}
              color={color}
              opacity={name === "tints" ? (missing ? 0 : TINT[contents]) : undefined}
            >
              {children}
            </g>
          ))}
        <path
          id={`${id}-glow`}
          ref={halo}
          d={d}
          stroke={light}
          fill="none"
          strokeWidth={line.width + 8}
          opacity={0}
          visibility={missing || empty ? "hidden" : undefined}
        />
      </defs>
      <g
        id={`${id}-flow`}
        ref={marks}
        stroke={vacuum ? "var(--pluto-gray-l11)" : line.tubular ? light : "white"}
        fill="none"
        strokeWidth={vacuum ? 1.4 : width}
        opacity={0}
        visibility={missing || empty ? "hidden" : undefined}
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
    </>
  );
};
