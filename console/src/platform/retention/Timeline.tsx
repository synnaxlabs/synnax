// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel, ranger } from "@synnaxlabs/client";
import { useNow } from "@synnaxlabs/lyra/hooks";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Size, type TimeRange, TimeSpan } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";
import {
  type Draft,
  type Fate,
  fateOf,
  MIN_KEEP,
  nameKeep,
} from "@/platform/retention/rule";
import { SavedData } from "@/platform/saved-data";

const B = "retention-rule";

/** How close in pixels the pointer takes a limit, or a limit takes a round time. */
const REACH = 8;

const DAY = Number(TimeSpan.DAY.valueOf());
const HOUR = Number(TimeSpan.HOUR.valueOf());
const ROUND = [1, 2, 3, 7, 14, 30, 60, 90, 180, 365, 730, 1095].map((n) => n * DAY);

const isDimmed = (fate: Fate, active?: Fate): boolean =>
  active != null && active !== fate;

// Each of these is a hook of its own. In the timeline below, the compiler would keep
// neither result, and each move of the pointer would look at every range again.
const useFates = (
  draft: Draft,
  ranges: SavedData.LabeledRange[],
  pieces: SavedData.Piece[],
): ReadonlyMap<ranger.Key, Fate> =>
  new Map(ranges.map((r) => [r.key, fateOf(draft, r, pieces)]));
const useIsRangeDimmed =
  (fates: ReadonlyMap<ranger.Key, Fate>, active?: Fate) =>
  ({ key }: SavedData.DrawnRange): boolean =>
    isDimmed(fates.get(key) ?? "newer", active);

interface MarksProps extends Pick<SavedData.TimelineState, "layout"> {
  colors: ReadonlyMap<Fate, string>;
  /** The part of the rule that the others dim for. */
  active?: Fate;
}

interface FillsProps extends MarksProps {
  pieces: SavedData.Piece[];
}

/** Fills the time of each piece behind the bars. */
const Fills = ({ layout, colors, active, pieces }: FillsProps): ReactElement => (
  <>
    {pieces
      .filter(({ kind }) => kind !== "newer")
      .map(({ start, end, kind }) => (
        <SavedData.Fill
          key={start}
          layout={layout}
          view={{ start, end }}
          color={colors.get(kind)!}
          dimmed={isDimmed(kind, active)}
        />
      ))}
  </>
);

/** The data that goes lies on top of each bar, over the data that stays. */
const orderOf = ({ exceptions }: Draft): Fate[] => [
  "newer",
  ...exceptions.map(({ id }) => id),
  "goes",
];

const sizeOf = (bar: SavedData.Bar, fates: Fate[]): number =>
  fates.reduce((sum, fate) => sum + (bar.parts.get(fate) ?? 0), 0);

interface BarsProps extends MarksProps, Pick<SavedData.TimelineState, "bars" | "most"> {
  draft: Draft;
}

const Bars = ({
  layout,
  bars,
  most,
  colors,
  active,
  draft,
}: BarsProps): ReactElement => {
  const order = orderOf(draft);
  return (
    <>
      {order.map((fate, i) => (
        <SavedData.Bars
          key={fate}
          timeline={{ layout, bars, most }}
          color={colors.get(fate)!}
          partOf={(bar) => [
            sizeOf(bar, order.slice(0, i)),
            sizeOf(bar, order.slice(0, i + 1)),
          ]}
          dimmed={isDimmed(fate, active)}
        />
      ))}
    </>
  );
};

/** Where on the timeline data gets too old for the rule or for an exception. */
interface Limit {
  fate: Fate;
  keep: TimeSpan;
  time: number;
  x: number;
}

/** @returns the age at the point as a round time, a whole day, or a whole hour. */
const keepAt = (layout: SavedData.Layout, at: number, x: number): TimeSpan => {
  const age = Math.max(at - SavedData.timeAt(layout, x), Number(MIN_KEEP.valueOf()));
  const perPixel = SavedData.perPixel(layout);
  const unit = perPixel < HOUR / 2 ? HOUR : DAY;
  const round = ROUND.find((span) => Math.abs(span - age) < REACH * perPixel);
  return new TimeSpan(BigInt(round ?? Math.max(1, Math.round(age / unit)) * unit));
};

export interface TimelineProps {
  channels: channel.Key[];
  /** The time from the first saved sample to the last, or to when the rule deletes. */
  all: TimeRange;
  /** When the rule deletes for the first time, or now when it already does. */
  at: number;
  draft: Draft;
  /** What the draft does to the saved data, in order of time. */
  pieces: SavedData.Piece[];
  ranges: SavedData.LabeledRange[];
  colors: ReadonlyMap<Fate, string>;
  nameOf: (fate: Fate) => string;
  /** The part of the rule under the pointer, here or in the form. */
  lit?: Fate;
  onLight: (fate?: Fate) => void;
  /** The range under the pointer, here or in the list below. */
  hovered?: ranger.Key;
  onHover: (key?: ranger.Key) => void;
  /** Called with the time that a drag gives to a part. Absent when the user cannot. */
  onKeep?: (fate: Fate, keep?: TimeSpan) => void;
}

/** Shows the saved data over time, in the color of what the rule does to it. */
export const Timeline = ({
  channels,
  all,
  at,
  draft,
  pieces,
  ranges,
  colors,
  nameOf,
  lit,
  onLight,
  hovered,
  onHover,
  onKeep,
}: TimelineProps): ReactElement => {
  const now = useNow(Telem.Text.nextMidnight);
  const [dragged, setDragged] = useState<Fate>();
  const fates = useFates(draft, ranges, pieces);
  const colorOf = ({ key }: SavedData.DrawnRange): string | undefined =>
    colors.get(fates.get(key) ?? "newer");
  const timeline = SavedData.useTimeline({
    channels,
    stored: all,
    ranges,
    pieces,
    deletable: true,
  });
  const { layout, bars, most, pointer, overRange, overBar, grab, release } = timeline;
  const { view, left } = layout;

  const parts: { id: Fate; keep?: TimeSpan }[] = [
    { id: "newer", keep: draft.keep },
    ...draft.exceptions,
  ];
  const limits = parts.flatMap(({ id, keep }): Limit[] => {
    if (keep == null) return [];
    const time = at - Number(keep.valueOf());
    if (time < view.start || time > view.end) return [];
    return [{ fate: id, keep, time, x: SavedData.xOf(layout, time) }];
  });
  const limitAt = ({ x, y }: SavedData.Point): Limit | undefined =>
    onKeep == null || y < layout.top
      ? undefined
      : limits.find((limit) => Math.abs(limit.x - x) <= REACH);
  const dragging = dragged != null;
  const overLimit = dragging || pointer == null ? undefined : limitAt(pointer);
  const active = dragged ?? overLimit?.fate ?? lit;
  const isRangeDimmed = useIsRangeDimmed(fates, active);
  const chips = limits
    .filter(({ fate }) => fate === "newer" || fate === active)
    .map(({ fate, x, time }) => ({
      key: fate,
      left: SavedData.chipLeft(layout, x),
      text: SavedData.nameTime(time, Math.max(SavedData.perPixel(layout), HOUR), now),
      raised: fate === active,
    }));

  const shown = new Set(pieces.map(({ kind }) => kind));

  const handlePointerDown: SavedData.PointerHandler = (point, e) => {
    const limit = limitAt(point);
    if (limit == null || e.button !== 0) return;
    e.currentTarget.setPointerCapture(e.pointerId);
    grab();
    setDragged(limit.fate);
  };
  const handlePointerMove = ({ x }: SavedData.Point): boolean => {
    if (dragged == null) return false;
    // Past the oldest data, there is no time left to set but forever.
    onKeep?.(dragged, x <= left - REACH ? undefined : keepAt(layout, at, x));
    return true;
  };
  const endDrag = (): void => {
    setDragged(undefined);
    release();
  };

  const idle = !dragging && overLimit == null;
  return (
    <SavedData.Timeline
      timeline={timeline}
      cursor={idle ? undefined : "resize"}
      over={idle ? overBar : undefined}
      hovered={hovered}
      colorOf={colorOf}
      isDimmed={isRangeDimmed}
      behind={<Fills layout={layout} colors={colors} active={active} pieces={pieces} />}
      bars={
        <Bars
          layout={layout}
          bars={bars}
          most={most}
          colors={colors}
          active={active}
          draft={draft}
        />
      }
      handles={limits.map(({ fate, x }) => (
        <SavedData.Handle
          key={fate}
          layout={layout}
          x={x}
          color={colors.get(fate)!}
          lit={fate === active}
          draggable={onKeep != null}
        />
      ))}
      chips={chips}
      legend={["goes", ...parts.map(({ id }) => id)]
        .filter((fate) => shown.has(fate))
        .map((fate) => (
          <Text.Text
            key={fate}
            level="small"
            color={10}
            overflow="fade"
            className={CSS.cls(
              CSS.BE(B, "legend"),
              fate !== "goes" && fate !== "newer" && CSS.BEM(B, "legend", "exception"),
            )}
            onPointerEnter={() => onLight(fate)}
            onPointerLeave={() => onLight(undefined)}
          >
            <SavedData.Swatch color={colors.get(fate)}>{nameOf(fate)}</SavedData.Swatch>
          </Text.Text>
        ))}
      onHover={onHover}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={endDrag}
      onPointerCancel={endDrag}
    >
      {idle && overRange != null && (
        <SavedData.RangeCard
          timeline={timeline}
          range={{ ...overRange, color: colorOf(overRange) }}
        >
          <span>{nameOf(fates.get(overRange.key) ?? "newer")}</span>
        </SavedData.RangeCard>
      )}
      {idle && overBar != null && (
        <SavedData.BarCard timeline={timeline} bar={overBar}>
          {orderOf(draft).map((fate) => {
            const size = overBar.parts.get(fate);
            if (size == null) return null;
            const text = new Size(size).toString("semantic");
            return (
              <SavedData.Swatch key={fate} color={colors.get(fate)}>
                {`${nameOf(fate)}: ${text}`}
              </SavedData.Swatch>
            );
          })}
        </SavedData.BarCard>
      )}
      {overLimit != null && (
        <SavedData.Card timeline={timeline}>
          <strong>{nameKeep(overLimit.keep)}</strong>
          <span>Drag to change</span>
        </SavedData.Card>
      )}
    </SavedData.Timeline>
  );
};
