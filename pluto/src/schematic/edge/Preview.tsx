// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/edge/Preview.css";

import type { ReactElement } from "react";

import { CSS } from "@/css";
import { resolveSpec } from "@/schematic/edge/registry";
import type { Draw, Glyph } from "@/schematic/edge/spec";

// The x positions of the two marks that a line with a glyph repeats.
const MARKS = [8, 14];

const markOf = (glyph: Glyph | "hydraulic" | "pneumatic", x: number): ReactElement => {
  switch (glyph) {
    case "pneumatic":
      return (
        <path
          key={x}
          d={`M${x - 2.75},9.5L${x - 0.25},4.5M${x + 0.25},9.5L${x + 2.75},4.5`}
        />
      );
    case "hydraulic":
      return <path key={x} d={`M${x - 1.25},4V10H${x + 1.5}`} />;
    case "cross":
      return (
        <path
          key={x}
          d={`M${x - 1.75},5.25L${x + 1.75},8.75M${x - 1.75},8.75L${x + 1.75},5.25`}
        />
      );
    case "circle":
      return (
        <circle
          key={x}
          cx={x}
          cy={7}
          r={1.75}
          className={CSS.BE("line-preview", "hub")}
        />
      );
  }
};

const bodyOf = (draw: Draw): ReactElement => {
  if (draw === "vacuum")
    return <path d="M1,4H21M1,10H21" stroke="var(--pluto-gray-l7)" />;
  if (draw === "tube" || draw === "hydraulic" || draw === "pneumatic")
    return (
      <>
        <path d="M1,5H21M1,9H21" />
        {draw !== "tube" && markOf(draw, 11)}
      </>
    );
  if (draw === "jacketed")
    return (
      <>
        <path d="M1,5.5H21M1,8.5H21" />
        <path d="M1,2.5H21M1,11.5H21" strokeDasharray="2.5 1.5" />
      </>
    );
  if (draw === "hose")
    return <path d="M1,5q2.5,-1.5,5,0t5,0t5,0t5,0M1,9q2.5,-1.5,5,0t5,0t5,0t5,0" />;
  const { glyph, dashed, heavy } = draw;
  return (
    <>
      <path
        d="M1,7H21"
        strokeWidth={heavy ? 2.5 : undefined}
        strokeDasharray={dashed === true ? "3 2" : undefined}
      />
      {glyph != null && MARKS.map((x) => markOf(glyph, x))}
    </>
  );
};

export interface PreviewProps {
  /** variant is the kind of a line. Without one, the preview stands for many lines. */
  variant?: string;
  className?: string;
}

/** Preview draws a short sample of a line of the variant, as the canvas draws it. */
export const Preview = ({ variant, className }: PreviewProps): ReactElement => {
  const spec = variant == null ? null : resolveSpec(variant);
  return (
    <svg viewBox="0 0 22 14" className={CSS.cls(CSS.B("line-preview"), className)}>
      <title>{spec?.name ?? "Lines"}</title>
      {spec == null ? <path d="M1,10.5H9.5V3.5H21" /> : bodyOf(spec.draw)}
    </svg>
  );
};
