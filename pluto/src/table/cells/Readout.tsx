// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Readout.css";

import type { table } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { bounds, box, color, type location } from "@synnaxlabs/x";
import type { CSSProperties, FC, ReactElement, ReactNode } from "react";

import { Channel } from "@/channel";
import { CSS } from "@/css";
import { Content } from "@/table/cells/Cell";
import type { VariantProps } from "@/table/cells/Cells";
import { defaultPlace, FLEX, middleOf, SIDE } from "@/table/cells/place";
import { Problems, type ProblemsProps } from "@/table/cells/Problems";
import { useShownText } from "@/table/cells/shownText";
import { useWatched } from "@/table/cells/watched";
import { telem } from "@/telem/aether";
import { Text as PText } from "@/text";
import type { text } from "@/text/aether";
import { BandStrip } from "@/vis/bandStrip";
import { Options } from "@/vis/options";
import { Problem } from "@/vis/problem";
import { Readout as BaseReadout } from "@/vis/readout";
import { staleness } from "@/vis/staleness/aether";
import { StringValue } from "@/vis/stringValue";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

interface KindProps
  extends
    Omit<VariantProps<table.ReadoutCellConfig>, "align" | "textStyle" | "textColor">,
    Omit<BaseReadout.UseKindReturn, "kind"> {
  /** How the reading draws. It has a color only when a person picked one. */
  look: text.Look;
  /** Where the reading goes. */
  place: location.XY;
  /** Whether the cell fades while a person looks at others. */
  faded: boolean;
}

const STATE = CSS.variable("table-state");
const SHIFT = CSS.variable("table-shift");

const BAR_HEIGHT = 3;
const BAR_RADIUS = BAR_HEIGHT / 2;
const BAR_BOTTOM = 4;
const BAR_INSET = 16;

/** The height that a bar and the line under it take from the content of a cell. */
const footerOf = (bottomInset: number): number => bottomInset + BAR_BOTTOM + BAR_HEIGHT;

const barBox = (cell: box.Box, bottomInset: number): box.Box => {
  const inset = Math.min(BAR_INSET, box.width(cell) / 4);
  return box.construct(
    { x: inset, y: box.height(cell) - footerOf(bottomInset) },
    { width: box.width(cell) - 2 * inset, height: BAR_HEIGHT },
  );
};

interface BarProps {
  cell: box.Box;
  bottomInset: number;
  children: ReactNode;
}

// Bar is a slim track at the bottom of a cell. A redline fills it on the canvas, so the
// track on the page takes the geometry of barBox.
const Bar = ({ cell, bottomInset, children }: BarProps): ReactElement => {
  const bar = barBox(cell, bottomInset);
  const style: CSSProperties = {
    left: box.left(bar),
    bottom: BAR_BOTTOM + bottomInset,
    width: box.width(bar),
    height: BAR_HEIGHT,
    borderRadius: BAR_RADIUS,
  };
  return (
    <div className={CSS.BE("table", "bar")} style={style}>
      {children}
    </div>
  );
};

interface FrameProps
  extends
    Pick<
      KindProps,
      | "cellKey"
      | "channel"
      | "box"
      | "bottomInset"
      | "look"
      | "place"
      | "unreadable"
      | "deleted"
      | "faded"
    >,
    Pick<ProblemsProps, "stale" | "received" | "unmatched"> {
  /** What the bar under the content shows. A cell with no bar leaves it out. */
  bar?: ReactNode;
  /** Whether the cell draws a sparkline. Only a number does. */
  hasSparkline?: boolean;
  children?: ReactNode;
}

/** @returns how far the two words of a deleted channel can move and still fit. */
const deletedShift = ({ sizes, typography }: Theming.Theme, height: number): number =>
  Math.max(height - 2 * typography.small.lineHeight * sizes.base, 0);

const Frame = ({
  cellKey,
  channel,
  box: b,
  bottomInset = 0,
  look,
  place,
  unreadable,
  deleted,
  faded,
  stale,
  received,
  unmatched,
  bar: readingBar,
  hasSparkline = false,
  children,
}: FrameProps): ReactElement => {
  const t = Theming.use();
  const watched = useWatched();
  const height = box.height(b);
  // A deleted channel has no reading for the bar to show.
  const bar = deleted ? undefined : readingBar;
  const middle = middleOf(t, {
    place,
    height,
    size: look.size,
    footer: bar == null ? 0 : footerOf(bottomInset),
  });
  const maxShift = deleted ? deletedShift(t, height) : Infinity;
  const shift = bounds.clamp([-maxShift, maxShift], 2 * middle - height);
  const style: CSSProperties = {
    justifyContent: FLEX[place.x],
    textAlign: place.x,
    [SHIFT]: `${shift}px`,
  };
  // The clock never covers the start of a reading. A number beside a sparkline starts
  // clear of it, unless it is at the top.
  const isCovered = place.x === "left" && (place.y === "top" || !hasSparkline);
  return (
    <Content kind="readout" faded={faded} style={style}>
      {deleted && <Channel.Deleted />}
      <Problems
        cellKey={cellKey}
        watched={watched}
        channel={channel}
        stale={stale}
        received={received}
        unmatched={unmatched}
        unreadable={unreadable}
        deleted={deleted ? [channel] : []}
        side={isCovered ? "right" : "left"}
      />
      {children}
      {bar != null && (
        <Bar cell={b} bottomInset={bottomInset}>
          {bar}
        </Bar>
      )}
    </Content>
  );
};

// The color is for text on the page. A number on the canvas takes only a color that the
// person picked, because the canvas may replace it to keep the number legible.
const useTextColor = ({
  look,
  fill,
}: Pick<KindProps, "look" | "fill">): color.Color => {
  const t = Theming.use();
  return look.color ?? theme.textOn(t, t.colors.gray.l11, fill);
};

// At the right of a column, every kind of content ends at one line. At the left, a
// number leaves room for its negative sign.
const sideOf = ({ sizes }: Theming.Theme, { x }: location.XY): number | undefined =>
  x === "right" ? SIDE * sizes.base : undefined;

// The text of a deleted channel takes the place of the dashes.
const placeholderOf = (deleted: boolean): string | undefined =>
  deleted ? undefined : BaseReadout.PLACEHOLDER;

const NumberReadout = ({ loading, ...props }: KindProps): ReactElement => {
  const {
    cellKey,
    channel,
    rollingAverage,
    precision,
    notation,
    units,
    borderRadius,
    look,
    redline,
    sparkline,
    place,
    box: b,
    stalenessTimeout,
    deleted,
    faded,
    fill,
    bottomInset = 0,
  } = props;
  const t = Theming.use();
  const unitsProps = PText.usePageProps(value.unitsLook(look.size));
  const source = telem.streamChannelValue({ channel, rollingAverage, units });
  const { unit, mismatched } = BaseReadout.useUnit(channel, units);
  const hasRedline = redline.bands.length > 0;
  const {
    stale,
    received,
    groupWidth,
    width: unitsLeft,
    units: shown = unit,
  } = Value.use({
    look,
    fill,
    aetherKey: cellKey,
    box: loading ? box.ZERO : b,
    telem: source,
    stalenessTimeout,
    precision,
    notation,
    location: place,
    side: sideOf(t, place),
    // A sparkline leaves little room, so the units show beside one only when a person
    // could take the number for one in the unit of the channel.
    group:
      unit === ""
        ? undefined
        : { width: box.width(b), units: unit, optional: sparkline.visible },
    sparkline: sparkline.visible
      ? {
          ...Value.sparklineSources({
            channel,
            others: sparkline.channels,
            timeSpan: sparkline.timeSpan,
            units: unit,
          }),
          overlaid: sparkline.overlaid,
          filled: sparkline.style === "area",
          redline: sparkline.redlineVisible && !mismatched ? redline : undefined,
        }
      : undefined,
    clip: true,
    borderRadius,
    footer: hasRedline ? footerOf(bottomInset) : 0,
    placeholder: placeholderOf(deleted),
    faded,
  });
  return (
    <Frame
      {...props}
      stale={stale}
      received={received}
      hasSparkline={sparkline.visible}
      bar={
        hasRedline ? (
          <BandStrip.BandStrip
            aetherKey={`${cellKey}-redline`}
            box={barBox(b, bottomInset)}
            source={source}
            scale={redline}
            stalenessTimeout={stalenessTimeout}
            borderRadius={BAR_RADIUS}
            faded={faded}
          />
        ) : undefined
      }
    >
      {groupWidth != null && !loading && !deleted && (
        <Text.Text
          {...unitsProps}
          color={theme.mutedTextOn(t, fill)}
          className={CSS.BE("table", "units")}
          style={{ ...unitsProps.style, left: unitsLeft }}
        >
          {shown}
        </Text.Text>
      )}
    </Frame>
  );
};

const TextReadout = (props: KindProps): ReactElement => {
  const {
    cellKey,
    channel,
    look,
    box: b,
    place,
    fill,
    stalenessTimeout,
    deleted,
    faded,
  } = props;
  const color = useTextColor(props);
  const t = Theming.use();
  const { base } = t.sizes;
  const height = box.height(b);
  const middle = middleOf(t, { place, height, size: look.size });
  const half = Math.min(middle, height - middle);
  const { stale, received } = StringValue.use({
    look: { ...look, color },
    fill,
    aetherKey: cellKey,
    box: box.construct(
      { x: SIDE * base, y: middle - half },
      { width: Math.max(box.width(b) - 2 * SIDE * base, 0), height: 2 * half },
    ),
    justify: place.x,
    telem: telem.streamChannelStringValue({ channel }),
    stalenessTimeout,
    placeholder: placeholderOf(deleted),
    faded,
  });
  return <Frame {...props} stale={stale} received={received} />;
};

// Unnamed draws the number of a channel that names no entry where its name would show.
const Unnamed = (props: Value.UseProps): null => {
  Value.use(props);
  return null;
};

const NameReadout = ({ loading, ...props }: KindProps): ReactElement => {
  const {
    cellKey,
    channel,
    enumeration,
    look,
    box: b,
    place,
    stalenessTimeout,
    deleted,
    faded,
    fill,
    bottomInset = 0,
  } = props;
  const t = Theming.use();
  const nameColor = useTextColor(props);
  const nameProps = PText.usePageProps(look);
  const { states, ready, entry, unnamed, stale, received } = BaseReadout.useEntry({
    aetherKey: `${cellKey}-state`,
    loading,
    channel,
    enumeration,
    stalenessTimeout,
  });
  const name = entry == null ? undefined : Options.optionName(entry);
  useShownText(cellKey, deleted ? undefined : ready ? name : null);
  const hasBar = states.some((s) => s.color != null);
  const stateStyle = {
    [STATE]: color.hex(entry?.color),
    opacity: stale ? staleness.OPACITY : undefined,
  };
  return (
    <Frame
      {...props}
      stale={stale}
      received={received}
      unmatched={ready && received && entry == null}
      bar={
        hasBar ? (
          <div className={CSS.BE("table", "state")} style={stateStyle} />
        ) : undefined
      }
    >
      {entry != null && !deleted && (
        <Text.Text
          {...nameProps}
          variant="numeric"
          overflow="fade"
          color={color.cssString(nameColor)}
        >
          {Options.optionName(entry)}
        </Text.Text>
      )}
      {ready && entry == null && !unnamed && !deleted && (
        <BaseReadout.Placeholder look={look} fill={fill} />
      )}
      {unnamed && (
        <Unnamed
          look={look}
          fill={fill}
          aetherKey={cellKey}
          box={b}
          telem={telem.streamChannelValue({ channel })}
          location={place}
          side={sideOf(t, place)}
          stalenessTimeout={stalenessTimeout}
          clip
          footer={hasBar ? footerOf(bottomInset) : 0}
          placeholder={placeholderOf(deleted)}
          faded={faded}
        />
      )}
    </Frame>
  );
};

const KINDS: Record<BaseReadout.Kind, FC<KindProps>> = {
  number: NumberReadout,
  text: TextReadout,
  name: NameReadout,
};

/** Readout is a cell that shows the latest sample of any channel. */
export const Readout = (props: VariantProps<table.ReadoutCellConfig>): ReactElement => {
  const { align, textStyle, textColor, ...rest } = props;
  const { kind, ...loaded } = BaseReadout.useKind(props);
  const look = PText.useLook(textStyle, textColor);
  const faded = Problem.useIsFaded(props.cellKey);
  const Kind = KINDS[kind];
  const place = align ?? defaultPlace(props, kind === "text");
  return <Kind {...rest} {...loaded} look={look} place={place} faded={faded} />;
};
