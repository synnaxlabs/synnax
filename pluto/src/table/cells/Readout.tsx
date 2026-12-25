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
import { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming } from "@synnaxlabs/lyra/theming";
import { box, color, location, text } from "@synnaxlabs/x";
import type { CSSProperties, FC, ReactElement, ReactNode } from "react";

import { Channel } from "@/channel";
import { Color } from "@/color";
import { CSS } from "@/css";
import { Cell as Base } from "@/table/cells/Cell";
import type { CellProps } from "@/table/cells/Cells";
import { colorFallbacks } from "@/table/cells/Forms";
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

const CELL_BORDER = 1;
const BAR_HEIGHT = 3;
const BAR_RADIUS = BAR_HEIGHT / 2;
const BAR_BOTTOM = 4;
const BAR_INSET = 16;
// The part of the cell under its content.
const FOOTER = CELL_BORDER + BAR_BOTTOM + BAR_HEIGHT;
// The height of a digit, as a part of the font size.
const DIGIT_HEIGHT = 0.73;
const TEXT_INSET = 8;

const barBox = (cell: box.Box): box.Box => {
  const inset = Math.min(BAR_INSET, box.width(cell) / 4);
  return box.construct(
    { x: box.left(cell) + inset, y: box.bottom(cell) - FOOTER },
    { width: box.width(cell) - CELL_BORDER - 2 * inset, height: BAR_HEIGHT },
  );
};

interface BarProps {
  cell: box.Box;
  selected: boolean;
  children: ReactNode;
}

// Bar is a slim track at the bottom of a cell. A redline fills it on the canvas, so the
// track on the page takes the geometry of barBox.
const Bar = ({ cell, selected, children }: BarProps): ReactElement => {
  const bar = barBox(cell);
  // The page measures from inside the border, and a selected cell has none.
  const border = selected ? CELL_BORDER : 0;
  const style: CSSProperties = {
    right: box.left(bar) - box.left(cell) + border,
    bottom: BAR_BOTTOM + border,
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
  "cellKey" | "box" | "selected" | "onSelect" | "fillColor" | "level" | "deleted"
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
  selected,
  onSelect,
  fillColor,
  level,
  deleted,
  deletedColor,
  bar,
  children,
}: FrameProps): ReactElement => {
  const resolve = Color.useResolve();
  const { typography, sizes } = Theming.use();
  const handleSelect = (e: React.MouseEvent) => onSelect(cellKey, e);
  // The canvas centers a number in the cell and moves it up only as far as it needs to
  // clear the bar. The text on the page gets the room that moves it the same way.
  const digits = typography[level].size * sizes.base * DIGIT_HEIGHT;
  const room = 2 * (FOOTER + value.FOOTER_GAP) + digits - box.height(b);
  // Use the column-driven box width, not the natural width of the content: when row
  // indicators are hidden, the first data row determines column widths via
  // table-layout: fixed, so the cell must be locked to the stored column size or
  // canvas/DOM alignment drifts.
  const cellStyle = {
    width: box.width(b),
    backgroundColor: color.cssString(resolve(fillColor)),
    [BAR_ROOM]: bar == null ? undefined : `${Math.max(0, room)}px`,
  };
  return (
    <Base
      id={cellKey}
      selected={selected}
      height={box.height(b)}
      onClick={handleSelect}
      onContextMenu={handleSelect}
      style={cellStyle}
      className={CSS.cls(
        Menu.CONTEXT_TARGET,
        selected && Menu.CONTEXT_SELECTED,
        CSS.BEM("table", "cell", "readout"),
      )}
    >
      {deleted && <Channel.Deleted color={deletedColor} />}
      {children}
      {bar != null && (
        <Bar cell={b} selected={selected}>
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
}: Pick<ReadoutConfig, "textColor" | "stalenessColor">) => {
  const resolve = Color.useResolve();
  const theme = Theming.use();
  return {
    color: resolve(textColor) ?? colorFallbacks.textColor(theme),
    stalenessColor: Staleness.resolveColor(resolve(stalenessColor), theme),
  };
};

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
    box: b,
    stalenessTimeout,
    deleted,
    textColor,
    fillColor,
  } = props;
  const resolve = Color.useResolve();
  const colors = useColors(props);
  const sample = Value.numberSource({ channel, rollingAverage });
  const hasRedline = redline.bands.length > 0;
  // A number with a sparkline has no fixed place to put its units beside.
  const showUnits = units !== "" && !sparkline.visible;
  const {
    stale,
    received,
    width: unitsLeft,
  } = Value.use({
    ...colors,
    color: resolve(textColor),
    fill: resolve(fillColor),
    aetherKey: cellKey,
    box: loading ? box.ZERO : b,
    telem: Value.stringSource({ channel, rollingAverage, precision, notation }),
    level,
    stalenessTimeout,
    precision,
    notation,
    location: sparkline.visible ? sparkline.valueLocation : location.CENTER,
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
    footer: hasRedline ? FOOTER : 0,
  });
  return (
    <Frame
      {...props}
      deletedColor={stale ? colors.stalenessColor : undefined}
      bar={
        hasRedline ? (
          <BandStrip.BandStrip
            aetherKey={redlineKey(cellKey)}
            box={barBox(b)}
            source={sample}
            scale={redline}
            stale={stale}
            borderRadius={BAR_RADIUS}
          />
        ) : undefined
      }
    >
      {showUnits && received && !loading && !deleted && (
        <Text.Text
          level={text.downLevel(level)}
          weight={400}
          color={9}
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
  const { cellKey, channel, level, box: b, stalenessTimeout } = props;
  const colors = useColors(props);
  const { stale } = StringValue.use({
    ...colors,
    aetherKey: cellKey,
    box: box.construct(
      { x: box.left(b) + TEXT_INSET, y: box.top(b) },
      { width: Math.max(box.width(b) - 2 * TEXT_INSET, 0), height: box.height(b) },
    ),
    justify: "center",
    telem: telem.streamChannelStringValue({ channel }),
    level,
    stalenessTimeout,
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
    fillColor,
  } = props;
  const resolve = Color.useResolve();
  const colors = useColors(props);
  const { states, entry, unnamed, stale } = BaseReadout.useEntry({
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
      {unnamed && (
        <Unnamed
          {...colors}
          color={resolve(textColor)}
          fill={resolve(fillColor)}
          aetherKey={cellKey}
          box={b}
          telem={Value.stringSource({ channel })}
          level={level}
          location={location.CENTER}
          stalenessTimeout={stalenessTimeout}
          clip
          footer={hasBar ? FOOTER : 0}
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
