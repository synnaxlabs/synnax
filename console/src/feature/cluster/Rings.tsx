// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/cluster/Rings.css";

import type { metrics } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { CORE_RADIUS, CORE_SIZE } from "@/feature/cluster/layout";
import { type Metric, sharesOf } from "@/feature/cluster/load";
import { CSS } from "@/platform/css";

const B = "cluster-rings";

/** From the outside in. */
const METRICS: Metric[] = ["disk", "memory", "cpu"];

/** What the picture shows alone while the pointer is on it. */
export interface Focus {
  metric: Metric;
  /** Whether it is the part that the next 24 hours add. */
  isNext?: boolean;
}

const EDGE = 4;
const STEP = 11;

export interface RingsProps {
  /** Absent for a Core that says nothing, which gets empty rings. */
  load?: metrics.Load;
  focus: Focus | null;
  onFocus: (focus: Focus | null) => void;
}

/** Draws how full the disk, the memory, and the CPU of a Core are, as rings. */
export const Rings = ({ load, focus, onFocus }: RingsProps): ReactElement => {
  const shares = load == null ? {} : sharesOf(load);
  return (
    <svg
      viewBox={`0 0 ${CORE_SIZE} ${CORE_SIZE}`}
      aria-hidden="true"
      className={CSS.B(B)}
    >
      {METRICS.map((metric, i) => {
        const r = CORE_RADIUS - EDGE - i * STEP;
        const ring = { cx: CORE_RADIUS, cy: CORE_RADIUS, r };
        const around = 2 * Math.PI * r;
        const share = shares[metric];
        return (
          <g
            key={metric}
            className={CSS.cls(
              CSS.BE(B, "ring"),
              CSS.BEM(B, "ring", metric),
              focus != null && focus.metric !== metric && CSS.BEM(B, "ring", "faint"),
            )}
          >
            <circle {...ring} className={CSS.BE(B, "track")} />
            {share != null && (
              <>
                {share.next > 0 && (
                  <circle
                    {...ring}
                    className={CSS.BE(B, "next")}
                    strokeDasharray={`${around * share.next} ${around}`}
                    strokeDashoffset={-around * share.now}
                  />
                )}
                <circle
                  {...ring}
                  className={CSS.BE(B, "now")}
                  strokeDasharray={around}
                  strokeDashoffset={around * (1 - share.now)}
                />
                <circle
                  {...ring}
                  className={CSS.BE(B, "hit")}
                  onPointerEnter={() => onFocus({ metric })}
                  onPointerLeave={() => onFocus(null)}
                />
              </>
            )}
          </g>
        );
      })}
    </svg>
  );
};

const ENTRIES: { name: string; focus: Focus }[] = [
  { name: "Disk", focus: { metric: "disk" } },
  { name: "Disk, next 24 hours", focus: { metric: "disk", isNext: true } },
  { name: "Memory", focus: { metric: "memory" } },
  { name: "CPU", focus: { metric: "cpu" } },
];

export interface LegendProps extends Pick<RingsProps, "onFocus"> {
  hasLoads: boolean;
  hasDelays: boolean;
}

/** Names the rings. The pointer on a name shows that value in every Core. */
export const Legend = ({ hasLoads, hasDelays, onFocus }: LegendProps): ReactElement => (
  <div className={CSS.BE(B, "legend")}>
    {(hasLoads ? ENTRIES : []).map(({ name, focus }) => (
      <span
        key={name}
        className={CSS.cls(CSS.BE(B, "entry"), CSS.BEM(B, "ring", focus.metric))}
        onPointerEnter={() => onFocus(focus)}
        onPointerLeave={() => onFocus(null)}
      >
        <i
          className={CSS.cls(
            CSS.BE(B, "mark"),
            focus.isNext && CSS.BEM(B, "mark", "next"),
          )}
        />
        {name}
      </span>
    ))}
    {hasDelays && <span className={CSS.BE(B, "hint")}>Longer link: more delay</span>}
  </div>
);
