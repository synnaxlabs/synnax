// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/cells/Readout.css";

import { table } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { theme } from "@synnaxlabs/lyra/theme";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, location, text } from "@synnaxlabs/x";
import type { CSSProperties, FC, ReactElement, ReactNode } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import { Cell as Base } from "@/table/cells/Cell";
import type { CellProps } from "@/table/cells/Cells";
import { telem } from "@/telem/aether";
import { BandStrip } from "@/vis/bandStrip";
import { Options } from "@/vis/options";
import { Readout as BaseReadout } from "@/vis/readout";
import { Staleness } from "@/vis/staleness";
import { staleness } from "@/vis/staleness/aether";
import { StringValue } from "@/vis/stringValue";
import { Value } from "@/vis/value";
import { value } from "@/vis/value/aether";

export const readoutConfigZ = table.readoutCellConfigZ;
export type ReadoutConfig = table.ReadoutCellConfig;

interface KindProps
  extends
    CellProps<ReadoutConfig>,
    Pick<BaseReadout.UseKindReturn, "loading" | "deleted"> {}

/** @returns the key of the canvas element that draws the redline of a readout. */
export const redlineKey = (cellKey: string): string => `${cellKey}-redline`;

const STATE = CSS.variable("table-state");
const BAR_ROOM = CSS.variable("table-bar-room");

const BAR_HEIGHT = 3;
const BAR_RADIUS = BAR_HEIGHT / 2;
const BAR_BOTTOM = 4;
const BAR_INSET = 16;
// The height of a digit, as a part of the font size.
const DIGIT_HEIGHT = 0.73;
const TEXT_INSET = 8;

/** The height that a bar and the line under it take from the content of a cell. */
const footerOf = (bottomInset: number): number => bottomInset + BAR_BOTTOM + BAR_HEIGHT;

const barBox = (cell: box.Box, bottomInset: number): box.Box => {
  const inset = Math.min(BAR_INSET, box.width(cell) / 4);
  return box.construct(
    { x: box.left(cell) + inset, y: box.bottom(cell) - footerOf(bottomInset) },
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
    left: box.left(bar) - box.left(cell),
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

interface FrameProps extends Pick<
  KindProps,
  | "cellKey"
  | "box"
  | "borderRadius"
  | "selected"
  | "onSelect"
  | "fill"
  | "bottomInset"
  | "level"
  | "deleted"
> {
  /** The color of the deleted channel text. */
  deletedColor?: color.Color;
  /** What the bar under the content shows. A cell with no bar leaves it out. */
  bar?: ReactNode;
  children?: ReactNode;
}

const Frame = ({
  cellKey,
  box: b,
  borderRadius,
  selected,
  onSelect,
  fill,
  bottomInset = 0,
  level,
  deleted,
  deletedColor,
  bar,
  children,
}: FrameProps): ReactElement => {
  const { typography, sizes } = Theming.use();
  // The canvas centers a number in the cell and moves it up only as far as it needs to
  // clear the bar. The text on the page gets the room that moves it the same way.
  const digits = typography[level].size * sizes.base * DIGIT_HEIGHT;
  const room = 2 * (footerOf(bottomInset) + value.FOOTER_GAP) + digits - box.height(b);
  const cellStyle = {
    [BAR_ROOM]: bar == null ? undefined : `${Math.max(0, room)}px`,
  };
  return (
    <Base
      cellKey={cellKey}
      box={b}
      borderRadius={borderRadius}
      fill={fill}
      selected={selected}
      onSelect={onSelect}
      style={cellStyle}
      className={CSS.BEM("table", "cell", "readout")}
    >
      {deleted && <Channel.Deleted color={deletedColor} />}
      {children}
      {bar != null && (
        <Bar cell={b} bottomInset={bottomInset}>
          {bar}
        </Bar>
      )}
    </Base>
  );
};

// The color is for text on the page. A number on the canvas takes only a color that the
// person picked, because the canvas may replace it to keep the number legible.
const useColors = ({
  textColor,
  stalenessColor,
  fill,
}: Pick<KindProps, "textColor" | "stalenessColor" | "fill">) => {
  const resolve = Color.useResolve();
  const t = Theming.use();
  return {
    color: resolve(textColor) ?? theme.textOn(t, t.colors.gray.l11, fill),
    stalenessColor: Staleness.resolveColor(resolve(stalenessColor), t),
  };
};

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
    level,
    redline,
    sparkline,
    location: place = location.CENTER_LEFT,
    box: b,
    stalenessTimeout,
    deleted,
    textColor,
    fill,
    bottomInset = 0,
  } = props;
  const resolve = Color.useResolve();
  const t = Theming.use();
  const colors = useColors(props);
  const sample = Value.numberSource({ channel, rollingAverage });
  const hasRedline = redline.bands.length > 0;
  // A number with a sparkline has no fixed place to put its units beside.
  const showUnits = units !== "" && !sparkline.visible;
  const {
    stale,
    groupWidth,
    width: unitsLeft,
  } = Value.use({
    ...colors,
    color: resolve(textColor),
    fill,
    aetherKey: cellKey,
    box: loading ? box.ZERO : b,
    telem: Value.stringSource({ channel, rollingAverage, precision, notation }),
    level,
    stalenessTimeout,
    precision,
    notation,
    location: sparkline.visible ? place : location.CENTER,
    group: showUnits ? { width: box.width(b), units, sample } : undefined,
    sparkline: sparkline.visible
      ? {
          ...Value.sparklineSources({
            channel,
            others: sparkline.channels,
            timeSpan: sparkline.timeSpan,
          }),
          overlaid: sparkline.overlaid,
          filled: sparkline.style === "area",
          redline: sparkline.redlineVisible ? redline : undefined,
        }
      : undefined,
    clip: true,
    borderRadius,
    footer: hasRedline ? footerOf(bottomInset) : 0,
    placeholder: placeholderOf(deleted),
  });
  return (
    <Frame
      {...props}
      deletedColor={stale ? colors.stalenessColor : undefined}
      bar={
        hasRedline ? (
          <BandStrip.BandStrip
            aetherKey={redlineKey(cellKey)}
            box={barBox(b, bottomInset)}
            source={sample}
            scale={redline}
            stale={stale}
            borderRadius={BAR_RADIUS}
          />
        ) : undefined
      }
    >
      {showUnits && groupWidth != null && !loading && !deleted && (
        <Text.Text
          level={text.downLevel(level)}
          weight={400}
          color={theme.mutedTextOn(t, fill)}
          className={CSS.BE("table", "units")}
          style={{ left: unitsLeft }}
        >
          {units}
        </Text.Text>
      )}
    </Frame>
  );
};

const TextReadout = (props: KindProps): ReactElement => {
  const { cellKey, channel, level, box: b, fill, stalenessTimeout, deleted } = props;
  const colors = useColors(props);
  const { stale } = StringValue.use({
    ...colors,
    fill,
    aetherKey: cellKey,
    box: box.construct(
      { x: box.left(b) + TEXT_INSET, y: box.top(b) },
      { width: Math.max(box.width(b) - 2 * TEXT_INSET, 0), height: box.height(b) },
    ),
    justify: "center",
    telem: telem.streamChannelStringValue({ channel }),
    level,
    stalenessTimeout,
    placeholder: placeholderOf(deleted),
  });
  return <Frame {...props} deletedColor={stale ? colors.stalenessColor : undefined} />;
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
    level,
    box: b,
    stalenessTimeout,
    deleted,
    textColor,
    fill,
    bottomInset = 0,
  } = props;
  const resolve = Color.useResolve();
  const colors = useColors(props);
  const { states, ready, entry, unnamed, stale } = BaseReadout.useEntry({
    aetherKey: `${cellKey}-state`,
    loading,
    channel,
    enumeration,
    stalenessTimeout,
  });
  const hasBar = states.some((s) => s.color != null);
  const nameColor = stale ? colors.stalenessColor : colors.color;
  const stateStyle = {
    [STATE]: color.hex(entry?.color),
    opacity: stale ? staleness.OPACITY : undefined,
  };
  return (
    <Frame
      {...props}
      deletedColor={stale ? colors.stalenessColor : undefined}
      bar={
        hasBar ? (
          <div className={CSS.BE("table", "state")} style={stateStyle} />
        ) : undefined
      }
    >
      {entry != null && !deleted && (
        <Text.Text
          level={level}
          variant="numeric"
          overflow="fade"
          color={color.cssString(nameColor)}
        >
          {Options.optionName(entry)}
        </Text.Text>
      )}
      {ready && entry == null && !unnamed && !deleted && (
        <BaseReadout.Placeholder level={level} fill={fill} />
      )}
      {unnamed && (
        <Unnamed
          {...colors}
          color={resolve(textColor)}
          fill={fill}
          aetherKey={cellKey}
          box={b}
          telem={Value.stringSource({ channel })}
          level={level}
          location={location.CENTER}
          stalenessTimeout={stalenessTimeout}
          clip
          footer={hasBar ? footerOf(bottomInset) : 0}
          placeholder={placeholderOf(deleted)}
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
export const Readout = (props: CellProps<ReadoutConfig>): ReactElement => {
  const { kind, loading, deleted } = BaseReadout.useKind(props);
  const Kind = KINDS[kind];
  return <Kind {...props} loading={loading} deleted={deleted} />;
};
