// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/framer/time/Timeline.css";

import { type ReactElement, useId } from "react";

import { CSS } from "@/platform/css";
import { SavedData } from "@/platform/saved-data";

const B = "framer-timeline";

/** The kind of the pieces that the ranges cover. */
export const IN_RANGES = "ranges";

/** How the bars of one kind of data look, and what the legend calls it. */
export interface Mark {
  color: string;
  name: string;
}

/** The marks of the data at the chosen time, and of the rest. */
export interface Marks {
  chosen: Mark;
  rest: Mark;
}

const MAX_LINES = 60;

export interface RangeMarksProps {
  timeline: Pick<SavedData.TimelineState, "layout" | "drawn">;
  hovered?: string;
  /** The stretches of chosen time, when they get a fill. */
  taken: SavedData.View[];
  marks: Marks;
}

/** Draws the ranges behind the bars, with the chosen time over them. */
export const RangeMarks = ({
  timeline: { layout, drawn },
  hovered,
  taken,
  marks,
}: RangeMarksProps): ReactElement => {
  const { view, top, bottom } = layout;
  // More lines than this read as noise, and the strip still shows each range.
  const lined = drawn.length <= MAX_LINES ? drawn : [];
  return (
    <>
      {lined.map(({ extent, range: { key, enclosing, color } }) => {
        if (enclosing && key !== hovered) return null;
        return (
          <SavedData.Block
            key={key}
            layout={layout}
            extent={extent}
            className={CSS.cls(
              CSS.BE(B, "band"),
              key === hovered && CSS.BEM(B, "band", "hovered"),
            )}
            style={SavedData.colored(color)}
          />
        );
      })}
      {taken.map((view) => (
        <SavedData.Fill
          key={view.start}
          layout={layout}
          view={view}
          color={marks.chosen.color}
        />
      ))}
      {lined.map(({ range: { key, start, end, color } }) => (
        <g
          key={key}
          className={CSS.cls(
            CSS.BE(B, "bounds"),
            key === hovered && CSS.BEM(B, "bounds", "hovered"),
          )}
          style={SavedData.colored(color)}
        >
          {[start, end]
            .filter((time) => time >= view.start && time <= view.end)
            .map((time) => {
              const x = SavedData.crisp(SavedData.xOf(layout, time));
              return <line key={time} x1={x} x2={x} y1={top} y2={bottom} />;
            })}
        </g>
      ))}
    </>
  );
};

export interface BarMarksProps {
  timeline: SavedData.BarsProps["timeline"];
  taken: SavedData.View[];
  keepRanges: boolean;
  marks: Marks;
}

/** Draws the bars, with the part at the chosen time in its own color. */
export const BarMarks = ({
  timeline,
  taken,
  keepRanges,
  marks,
}: BarMarksProps): ReactElement => {
  const clip = useId();
  const { layout } = timeline;
  return (
    <>
      <defs>
        <clipPath id={clip}>
          {taken.map((view) => (
            <SavedData.Block
              key={view.start}
              layout={layout}
              extent={SavedData.extentOf(layout, view)}
            />
          ))}
        </clipPath>
      </defs>
      <SavedData.Bars
        timeline={timeline}
        color={marks.rest.color}
        partOf={({ size }) => [0, size]}
      />
      <g clipPath={`url(#${clip})`}>
        <SavedData.Bars
          timeline={timeline}
          color={marks.chosen.color}
          partOf={({ size, parts }) => [
            keepRanges ? (parts.get(IN_RANGES) ?? 0) : 0,
            size,
          ]}
        />
      </g>
    </>
  );
};
