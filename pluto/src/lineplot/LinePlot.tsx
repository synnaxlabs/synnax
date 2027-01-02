// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type color as clientColor,
  DataType,
  DisconnectedError,
  lineplot,
  query,
  type ranger,
} from "@synnaxlabs/client";
import { Haul } from "@synnaxlabs/lyra/haul";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import {
  color,
  deep,
  type location,
  resolveWindow,
  type sticky,
  TimeRange,
  TimeSpan,
  TimeStamp,
  type Window,
} from "@synnaxlabs/x";
import {
  createContext,
  type CSSProperties,
  type ReactElement,
  type RefObject,
  use,
  useEffect,
  useRef,
  useState,
} from "react";

import { Channel } from "@/channel";
import { XAxis as BaseXAxis, YAxis as BaseYAxis } from "@/lineplot/Axis";
import { Frame, type FrameProps } from "@/lineplot/Frame";
import {
  Legend as BaseLegend,
  type LegendProps as BaseLegendProps,
} from "@/lineplot/Legend";
import { Line as BaseLine, type LineProps as BaseLineProps } from "@/lineplot/Line";
import { Measure } from "@/lineplot/measure";
import type { measure } from "@/lineplot/measure/aether";
import {
  useAxisRuleKeys,
  useDispatch,
  useIsMultiAxis,
  useLegend,
  useLine,
  useLineCount,
  useName,
  useProject,
  useRanges,
  useRedo,
  useRename,
  useRule,
  useTitle,
  useUndo,
  useXAxis,
  useXAxisChannel,
  useXAxisKeys,
  useYAxis,
  useYAxisKeys,
} from "@/lineplot/queries";
import { Range } from "@/lineplot/range";
import { Rule as BaseRule } from "@/lineplot/rule";
import { useKey } from "@/lineplot/Suspended";
import { Title as BaseTitle } from "@/lineplot/Title";
import { Tooltip } from "@/lineplot/tooltip";
import type { tooltip } from "@/lineplot/tooltip/aether";
import {
  pinAxisUnits,
  useAxisUnits,
  useAxisUnitsSelect,
  useLineUnits,
} from "@/lineplot/units";
import { Viewport as BaseViewport, type ViewportProps } from "@/lineplot/Viewport";
import { Project } from "@/project";
import { Ranger } from "@/ranger";
import { Synnax } from "@/synnax";
import { telem } from "@/telem/aether";
import type { Viewport } from "@/viewport";
import { Problem } from "@/vis/problem";

export const axisLabel = (key: lineplot.AxisKey): string => key.toUpperCase();

const AXIS_LOCATIONS: Record<lineplot.AxisKey, location.Outer> = {
  y1: "left",
  y2: "right",
  y3: "left",
  y4: "right",
  x1: "bottom",
};

const LOCATION_ICONS: Record<location.Outer, Icon.ReactElement> = {
  left: <Icon.Axis.Left />,
  right: <Icon.Axis.Right />,
  top: <Icon.Axis.Top />,
  bottom: <Icon.Axis.Bottom />,
};

/** @returns an icon showing the side of the plot an axis sits on. */
export const axisIcon = (key: lineplot.AxisKey): Icon.ReactElement =>
  LOCATION_ICONS[AXIS_LOCATIONS[key]];

interface UndoRedoProps {
  pKey: lineplot.Key;
}

const UndoRedo = ({ pKey }: UndoRedoProps): ReactElement => {
  const { undo } = useUndo({ key: pKey });
  const { redo } = useRedo({ key: pKey });
  return (
    <>
      <Shortcut.Handler command={Shortcut.UNDO_COMMAND} onRun={undo} />
      <Shortcut.Handler command={Shortcut.REDO_COMMAND} onRun={redo} />
    </>
  );
};

/**
 * @returns a function that applies actions as one undo step on an editable plot, and
 * returns false when the plot is not editable.
 */
const useEdit = (
  key: lineplot.Key,
  editable: boolean,
): ((actions: lineplot.Action[]) => boolean) => {
  const { dispatch } = useDispatch();
  return (actions: lineplot.Action[]): boolean => {
    if (!editable) return false;
    if (actions.length > 0) dispatch({ key, actions });
    return true;
  };
};

// A drag source removes the items that a drop reports, so a drop reports only the
// channels and ranges that the plot did not have.
const newChannels = (
  items: Channel.HaulItem[],
  existing: channel.Key[],
): Channel.HaulItem[] =>
  items.filter(
    ({ key }, i) =>
      !existing.includes(key) && items.findIndex((item) => item.key === key) === i,
  );

const newRanges = (
  items: Ranger.HaulItem[],
  existing: ranger.Ref[],
): Ranger.HaulItem[] =>
  items.filter(
    ({ key }, i) =>
      !existing.some((r) => r.variant === "key" && r.key === key) &&
      items.findIndex((item) => item.key === key) === i,
  );

const addChannels = (
  axisKey: lineplot.YAxisKey,
  items: Channel.HaulItem[],
): lineplot.Action[] =>
  items.map(({ key }) => lineplot.addChannel({ axisKey, channel: key }));

const addRanges = (items: Ranger.HaulItem[]): lineplot.Action[] =>
  items.map(({ key }) => lineplot.addRange({ range: { variant: "key", key } }));

/** The data types of the channels that a line plot cannot draw. */
export const UNPLOTTABLE_DATA_TYPES = [
  DataType.STRING,
  DataType.JSON,
  DataType.BYTES,
  DataType.VIDEO,
  DataType.UUID,
];

interface ChannelDrop {
  /** @returns the channel items of a drag that the plot can draw. */
  filter: (items: Haul.Item[]) => Channel.HaulItem[];
  /** @returns whether a drag holds a channel that the plot can draw. */
  canDrop: Haul.CanDrop;
}

const useChannelDrop = (): ChannelDrop => {
  const filter = Channel.useHaulFilter(UNPLOTTABLE_DATA_TYPES);
  return { filter, canDrop: ({ items }) => filter(items).length > 0 };
};

const orRange =
  (canDrop: Haul.CanDrop): Haul.CanDrop =>
  (state) =>
    canDrop(state) || Ranger.canDropHaulItem(state);

/** @returns whether an x axis draws each range from its zero. */
export const isRelative = ({ kind }: lineplot.XAxis): boolean =>
  kind.type === "time" && kind.mode === "relative";

/** A range that a line plot shows. */
export interface RangeSpec {
  /** Identifies the range. Unique among the ranges of a plot. */
  key: string;
  window: Window;
  /** The name of the range on a relative x axis. Defaults to key. */
  label?: string;
  /**
   * The color of each line of the range on a relative x axis that draws two or more
   * ranges. Otherwise, and with no color, each line keeps its own color.
   */
  color?: color.Crude;
  /** The stored reference that color comes from, for the legend. */
  pickedColor?: clientColor.Ref;
  /**
   * The time that a relative x axis draws at zero. A range with no zero does not draw
   * on a relative axis.
   */
  zero?: TimeStamp;
  /** True when zero is not the start of the range. */
  customZero?: boolean;
}

/** The line and range of a line on a relative x axis. */
export interface TraceKey {
  line: string;
  range: string;
}

/** @returns the key of the line that draws a stored line for a range. */
export const traceKey = ({ line, range }: TraceKey): string => `${line}/${range}`;

// Hover is the legend entry under the pointer: a line, a range, or a line of a range.
interface Hover {
  range?: string;
  line?: string;
}

interface HoverContextValue {
  hover: Hover | null;
  /** Whether a relative x axis draws at most one range, so channels are told apart. */
  byChannel?: boolean;
  hiddenRanges?: Set<string>;
  hiddenTraces?: Set<string>;
  /** The only stored lines that stay bright, as while a person points at a cause. */
  focused?: ReadonlySet<string> | null;
}

const HoverContext = createContext<HoverContextValue>({ hover: null });
HoverContext.displayName = "LinePlot.HoverContext";

// The opacity of the lines that the hovered legend entry or cause does not name.
const DIMMED_OPACITY = 0.25;

interface LineProps {
  pKey: lineplot.Key;
  lineKey: string;
  /** The unit of each axis of the line. */
  xUnits: string;
  yUnits: string;
  ranges?: RangeSpec[];
  relative: boolean;
  visible?: boolean;
}

const GROUPS_PER_COLUMN: Record<lineplot.Detail, number> = {
  low: 1 / 4,
  medium: 1 / 2,
  high: 1,
};

// A live window of a minute or less draws from the stream at once, so its lines report
// no loading while they have no data.
const LOADING_MIN_SPAN = Number(TimeSpan.minutes(1).valueOf());

const createTelemetry = (
  window: Window,
  xChannel: channel.Key | undefined,
  yChannel: channel.Key,
  aggregation: lineplot.Aggregation,
) => {
  const props = {
    window,
    xChannel: xChannel ?? 0,
    aggregation,
  };
  const y = { ...props, channel: yChannel };
  return {
    x:
      xChannel != null
        ? telem.channelData({ ...props, channel: xChannel })
        : telem.timeOf(y),
    y: telem.channelData(y),
    spacing: {
      // With no x channel, x is the time of y.
      x: xChannel != null ? telem.channelSpacing({ channel: xChannel }) : undefined,
      y: telem.channelSpacing({ channel: yChannel }),
    },
  };
};

// Line draws a stored line as one trace per range the plot shows. On an absolute x axis
// the traces are styled alike and split the time between them, and only the first has
// a legend entry, under the stored line's key. On a relative axis each trace takes its
// range's color, if any, and has its own legend entry under the range.
const Line = ({
  pKey,
  lineKey,
  xUnits,
  yUnits,
  ranges = [],
  relative,
  visible = true,
}: LineProps): ReactElement => {
  const line = useLine({ key: pKey, lineKey });
  const isMultiAxis = useIsMultiAxis({ key: pKey });
  // A deleted channel with no label has no name to add to its problem. Its axis tells
  // its line apart, unless every line uses that axis.
  const axisName = isMultiAxis ? axisLabel(line.yAxis) : "";
  const problemName = line.unnamed ? axisName : undefined;
  const xChannel = useXAxisChannel({ key: pKey, axisKey: "x1" });
  const units = {
    x: useLineUnits(xChannel, xUnits),
    y: useLineUnits(line.yChannel, yUnits),
  };
  const { hover, byChannel, hiddenRanges, hiddenTraces, focused } = use(HoverContext);
  const faded = focused != null && !focused.has(line.key);
  if (!relative) {
    const hovered = hover?.line === line.key;
    return (
      <>
        {ranges.map((range, i) => (
          <Trace
            key={i}
            line={line}
            problemName={problemName}
            xChannel={xChannel}
            units={units}
            window={range.window}
            aetherKey={i === 0 ? line.key : `${line.key}/${i}`}
            group={line.key}
            legend={i === 0}
            legendGroup={line.yAxis.toUpperCase()}
            visible={visible}
            opacity={faded || (hover != null && !hovered) ? DIMMED_OPACITY : 1}
            raised={hovered}
          />
        ))}
      </>
    );
  }
  return (
    <>
      {ranges.map((range) => {
        if (range.zero == null) return null;
        const key = traceKey({ line: line.key, range: range.key });
        const shown =
          visible &&
          hiddenRanges?.has(range.key) !== true &&
          hiddenTraces?.has(key) !== true;
        const hovered =
          hover != null &&
          hover.range === range.key &&
          (hover.line == null || hover.line === line.key);
        const dimmed =
          hover != null && (byChannel === true ? !hovered : hover.range !== range.key);
        const c = color.construct(range.color ?? line.color);
        return (
          <Trace
            key={key}
            line={line}
            problemName={problemName}
            xChannel={xChannel}
            units={units}
            window={range.window}
            aetherKey={key}
            legend
            legendGroup={range.key}
            visible={shown}
            zero={range.zero}
            tooltipGroup={line.key}
            tooltipLabel={range.label ?? range.key}
            color={c}
            opacity={faded || dimmed ? DIMMED_OPACITY : 1}
            raised={hovered}
          />
        );
      })}
    </>
  );
};

interface TraceProps extends Pick<BaseLineProps, "problemName"> {
  line: ReturnType<typeof useLine>;
  xChannel: channel.Key | undefined;
  units: BaseLineProps["units"];
  window: Window;
  aetherKey: string;
  legend: boolean;
  legendGroup: string;
  visible: boolean;
  zero?: TimeStamp;
  group?: string;
  tooltipGroup?: string;
  tooltipLabel?: string;
  color?: color.Color;
  opacity?: number;
  raised?: boolean;
}

const Trace = ({
  line,
  problemName,
  xChannel,
  units,
  window,
  aetherKey,
  legend,
  legendGroup,
  visible,
  zero,
  group,
  tooltipGroup,
  tooltipLabel,
  color: traceColor,
  opacity,
  raised = false,
}: TraceProps): ReactElement => {
  const { key, aggregation, detail, ...rest } = line;
  // JSX takes the rest object, so the compiler counts reads from it as changing later.
  const { yChannel, strokeWidth } = line;
  const telemetry = createTelemetry(window, xChannel, yChannel, aggregation);
  return (
    <BaseLine
      key={aetherKey}
      aetherKey={aetherKey}
      x={telemetry.x}
      y={telemetry.y}
      spacing={telemetry.spacing}
      xChannel={xChannel}
      units={units}
      problemGroup={key}
      problemName={problemName}
      visible={visible}
      legend={legend}
      groupsPerColumn={GROUPS_PER_COLUMN[detail]}
      loadingHidden={
        window.variant === "dynamic" && window.timeSpan <= LOADING_MIN_SPAN
      }
      legendGroup={legendGroup}
      {...rest}
      axis={line.yAxis}
      color={traceColor ?? line.color}
      strokeWidth={raised ? strokeWidth * 2 : strokeWidth}
      zero={zero}
      group={group}
      tooltipGroup={tooltipGroup}
      tooltipLabel={tooltipLabel}
      opacity={opacity}
      raised={raised}
    />
  );
};

interface TitleProps {
  pKey: lineplot.Key;
  editable: boolean;
}

const Title = ({ pKey: key, editable }: TitleProps): ReactElement | null => {
  const { visible, ...rest } = useTitle({ key });
  const name = useName({ key });
  const { update: rn } = useRename({});
  const handleChange = (name: string) => rn({ key, name });
  if (!visible) return null;
  return (
    <BaseTitle value={name} onChange={handleChange} disabled={!editable} {...rest} />
  );
};

interface LegendProps extends Pick<
  BaseLegendProps,
  | "ranges"
  | "hiddenRanges"
  | "onRangeColorChange"
  | "onRangeVisibleChange"
  | "onHoverChange"
> {
  pKey: lineplot.Key;
  editable: boolean;
  onLineVisibleChange?: BaseLegendProps["onLineVisibleChange"];
  /** The only stored lines whose entries stay bright, or null for all. */
  focused: ReadonlySet<string> | null;
}

const DEFAULT_LEGEND_POSITION = lineplot.legendZ.parse({}).position;

// A legend that no one moved starts inside the plot area, so it stays clear of the axes
// as they change size.
const LEGEND_START: sticky.XY = { ...DEFAULT_LEGEND_POSITION, x: 12 };
// A percentage is of the grid area here, so the cap adds the axes back to get half of
// the frame, the cap that a moved legend has.
const PLOT_AREA_STYLE: CSSProperties = {
  gridArea: "plot-start / plot-start / plot-end / plot-end",
  maxHeight:
    "calc((100% + var(--pluto-line-plot-top) + var(--pluto-line-plot-bottom)) / 2)",
};
const isDefaultPosition = (position: sticky.XY): boolean =>
  deep.equal(position, DEFAULT_LEGEND_POSITION);

const Legend = ({
  pKey: key,
  editable,
  onLineVisibleChange,
  ranges,
  focused,
  ...rest
}: LegendProps): ReactElement | null => {
  const { dispatch } = useDispatch();
  const legend = useLegend({ key });
  const project = useProject({ key });
  const handlePositionChange = (next: sticky.XY) => {
    if (!editable) return;
    // The stored default means that no one moved the legend, so a drag never stores it.
    const position = isDefaultPosition(next) ? { ...next, x: next.x + 0.01 } : next;
    dispatch({ key, actions: [lineplot.setLegendPosition({ position })] });
  };
  // On a relative axis each entry is a line of one range, and the color and the label
  // are the line's.
  const parseLine = (entryKey: string): string | undefined =>
    ranges == null ? entryKey : parseTraceKey(entryKey, ranges)?.line;
  const handleLineColorChange = (entryKey: string, color?: clientColor.Ref) => {
    const line = parseLine(entryKey);
    if (line == null) return;
    dispatch({ key, actions: [lineplot.setLineColor({ key: line, color })] });
  };
  const handleLineLabelChange = (entryKey: string, label: string) => {
    const line = parseLine(entryKey);
    if (line == null) return;
    dispatch({ key, actions: [lineplot.setLineLabel({ key: line, label })] });
  };
  const isFaded = (entryKey: string): boolean => {
    const line = parseLine(entryKey);
    return focused != null && (line == null || !focused.has(line));
  };
  if (legend.hidden) return null;
  const moved = !isDefaultPosition(legend.position);
  return (
    <Project.DocumentProvider value={project}>
      <BaseLegend
        isFaded={isFaded}
        onLineColorChange={editable ? handleLineColorChange : undefined}
        onLineLabelChange={editable ? handleLineLabelChange : undefined}
        onLineVisibleChange={onLineVisibleChange}
        position={moved ? legend.position : LEGEND_START}
        style={moved ? undefined : PLOT_AREA_STYLE}
        onPositionChange={handlePositionChange}
        ranges={ranges}
        {...rest}
      />
    </Project.DocumentProvider>
  );
};

interface AxisChildrenProps {
  pKey: lineplot.Key;
  editable: boolean;
  ranges?: RangeSpec[];
  hiddenLines?: Set<string>;
  onSelectRule?: (key: string) => void;
}

interface RuleProps {
  pKey: lineplot.Key;
  ruleKey: string;
  /** The unit of the axis, which the position is in. Empty shows the typed units. */
  axisUnits: string;
  editable: boolean;
  onSelectRule?: (key: string) => void;
}

const Rule = ({
  pKey,
  ruleKey,
  axisUnits,
  editable,
  onSelectRule,
}: RuleProps): ReactElement | null => {
  const { axis, label, position, color, lineWidth, lineDash, units } = useRule({
    key: pKey,
    ruleKey,
  });
  const edit = useEdit(pKey, editable);
  const apply = (action: lineplot.Action): void => {
    edit([action]);
  };
  const handleLabelChange = (label: string) =>
    apply(lineplot.setRuleLabel({ key: ruleKey, label }));
  const handlePositionChange = (position: number) =>
    edit([
      ...pinAxisUnits(axis, axisUnits),
      lineplot.setRulePosition({ key: ruleKey, position }),
    ]);
  const handleUnitsChange = (units: string) =>
    apply(lineplot.setRuleUnits({ key: ruleKey, units }));
  const handleClick = () => onSelectRule?.(ruleKey);
  return (
    <BaseRule.Rule
      aetherKey={ruleKey}
      label={label}
      position={position}
      color={color}
      lineWidth={lineWidth}
      lineDash={lineDash}
      units={axisUnits === "" ? units : axisUnits}
      onLabelChange={editable ? handleLabelChange : undefined}
      onPositionChange={editable ? handlePositionChange : undefined}
      onUnitsChange={editable && axisUnits === "" ? handleUnitsChange : undefined}
      onClick={handleClick}
    />
  );
};

interface RulesProps {
  pKey: lineplot.Key;
  axisKey: lineplot.AxisKey;
  editable: boolean;
  units: string;
  onSelectRule?: (key: string) => void;
}

const Rules = ({
  pKey,
  axisKey,
  editable,
  units,
  onSelectRule,
}: RulesProps): ReactElement => {
  const ruleKeys = useAxisRuleKeys({ key: pKey, axisKey });
  return (
    <>
      {ruleKeys.map((ruleKey) => (
        <Rule
          key={ruleKey}
          pKey={pKey}
          ruleKey={ruleKey}
          axisUnits={units}
          editable={editable}
          onSelectRule={onSelectRule}
        />
      ))}
    </>
  );
};

interface YAxisProps extends AxisChildrenProps {
  axisKey: lineplot.YAxisKey;
  xUnits: string;
  relative: boolean;
}

const YAxis = ({
  pKey: key,
  axisKey,
  xUnits,
  editable,
  ranges,
  relative,
  hiddenLines,
  onSelectRule,
}: YAxisProps): ReactElement => {
  const { axis, lineKeys, channels: existing } = useYAxis({ key, axisKey });
  const units = useAxisUnits({ key, axisKey });
  const unitsSelect = useAxisUnitsSelect({ key, axisKey });
  const edit = useEdit(key, editable);
  const { filter, canDrop } = useChannelDrop();
  const dropProps = Haul.useDropTarget({
    type: "channel_lineplot_y_axis",
    canDrop,
    onDrop: ({ items }) => {
      const channels = newChannels(filter(items), existing);
      return edit(addChannels(axisKey, channels)) ? channels : [];
    },
  });
  const handleLabelChange = (label: string) =>
    edit([lineplot.setAxisLabel({ key: axisKey, label })]);
  const { key: _axisKey, ...axisConfig } = axis;
  return (
    <BaseYAxis
      {...axisConfig}
      {...dropProps}
      units={units}
      unitsSelect={editable ? unitsSelect : undefined}
      location={AXIS_LOCATIONS[axisKey]}
      axisKey={axisKey}
      showGrid={axisKey === "y1"}
      onLabelChange={editable ? handleLabelChange : undefined}
    >
      {lineKeys.map((lineKey) => (
        <Line
          key={lineKey}
          pKey={key}
          lineKey={lineKey}
          xUnits={xUnits}
          yUnits={units.units}
          ranges={ranges}
          relative={relative}
          visible={hiddenLines == null || !hiddenLines.has(lineKey)}
        />
      ))}
      <Rules
        pKey={key}
        axisKey={axisKey}
        editable={editable}
        units={units.units}
        onSelectRule={onSelectRule}
      />
    </BaseYAxis>
  );
};

interface XAxisProps extends AxisChildrenProps {
  axisKey: lineplot.XAxisKey;
  rangeProviderProps?: Range.ProviderProps;
}

const XAxis = ({
  pKey: key,
  axisKey,
  editable,
  ranges,
  hiddenLines,
  onSelectRule,
  rangeProviderProps,
}: XAxisProps): ReactElement => {
  const edit = useEdit(key, editable);
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const channelDrop = useChannelDrop();
  const canDrop = orRange(channelDrop.canDrop);
  const plotRanges = useRanges({ key });
  const axis = useXAxis({ key, axisKey });
  const units = useAxisUnits({ key, axisKey });
  const unitsSelect = useAxisUnitsSelect({ key, axisKey });
  const dropProps = Haul.useDropTarget({
    type: "lineplot_x_axis",
    canDrop,
    onDrop: ({ items }) => {
      // An X axis has one channel, so only the first dropped channel applies.
      const channels = channelDrop.filter(items).slice(0, 1);
      const ranges = newRanges(Ranger.filterHaulItems(items), plotRanges);
      if (channels.length === 0)
        return edit(addRanges(ranges)) ? [...channels, ...ranges] : [];
      if (!editable) return [];
      // The kind of the axis follows the data type of the channel, so a channel that
      // is not in the cache is fetched before the dispatch.
      const setX = (ch: { key: channel.Key; dataType: DataType }) =>
        edit([
          lineplot.setXChannel(lineplot.xChannelPayload(ch, axis.kind)),
          ...addRanges(ranges),
        ]);
      const cached = client?.channels.watch(channels[0].key).getCached();
      if (query.isLive(cached)) setX(cached);
      else
        handleError(async () => {
          if (client == null) throw new DisconnectedError();
          setX(await client.channels.retrieve(channels[0].key));
        }, "Failed to set the x channel");
      return [...channels, ...ranges];
    },
  });
  const { key: _, kind: __, ...axisConfig } = axis;
  const relative = isRelative(axis);
  const yAxes = useYAxisKeys({ key });
  const handleLabelChange = (label: string) =>
    edit([lineplot.setAxisLabel({ key: axisKey, label })]);
  return (
    <BaseXAxis
      {...axisConfig}
      {...dropProps}
      units={units}
      unitsSelect={editable ? unitsSelect : undefined}
      type={relative ? "relative" : axis.kind.type === "time" ? "time" : "linear"}
      location={AXIS_LOCATIONS[axisKey]}
      axisKey={axisKey}
      showGrid={axisKey === "x1"}
      onLabelChange={editable ? handleLabelChange : undefined}
    >
      {yAxes.map((yAxisKey) => (
        <YAxis
          key={yAxisKey}
          pKey={key}
          axisKey={yAxisKey}
          xUnits={units.units}
          editable={editable}
          ranges={ranges}
          relative={relative}
          hiddenLines={hiddenLines}
          onSelectRule={onSelectRule}
        />
      ))}
      <Rules
        pKey={key}
        axisKey={axisKey}
        editable={editable}
        units={units.units}
        onSelectRule={onSelectRule}
      />
      {!relative && (
        <Range.Provider {...rangeProviderProps} breaksDisabled={axisKey !== "x1"} />
      )}
    </BaseXAxis>
  );
};

const FIRST_Y_AXIS: lineplot.YAxisKey = "y1";

/**
 * Adds a channel dropped on the plot area to the first Y axis, and a range to the plot.
 */
const usePlotDrop = (
  key: lineplot.Key,
  editable: boolean,
): Haul.UseDropTargetReturn => {
  const edit = useEdit(key, editable);
  const { channels: existing } = useYAxis({ key, axisKey: FIRST_Y_AXIS });
  const plotRanges = useRanges({ key });
  const channelDrop = useChannelDrop();
  const canDrop = orRange(channelDrop.canDrop);
  return Haul.useDropTarget({
    type: "lineplot_plot",
    canDrop,
    onDrop: ({ items }) => {
      const channels = newChannels(channelDrop.filter(items), existing);
      const ranges = newRanges(Ranger.filterHaulItems(items), plotRanges);
      const actions = [...addChannels(FIRST_Y_AXIS, channels), ...addRanges(ranges)];
      return edit(actions) ? [...channels, ...ranges] : [];
    },
  });
};

interface UseViewportResetParams {
  key: lineplot.Key;
  relative: boolean;
}

// useViewportReset resets the view when the first lines appear, and when the x axis
// changes between absolute and relative time, because a zoom in one means nothing in
// the other.
const useViewportReset = ({
  key,
  relative,
}: UseViewportResetParams): RefObject<Viewport.UseRefValue | null> => {
  const lineCount = useLineCount({ key });
  const viewportRef = useRef<Viewport.UseRefValue | null>(null);
  const prev = useRef({ lineCount, relative });
  useEffect(() => {
    const linesAppeared = prev.current.lineCount === 0 && lineCount !== 0;
    const modeChanged = prev.current.relative !== relative;
    prev.current = { lineCount, relative };
    if (linesAppeared || modeChanged) viewportRef.current?.reset();
  }, [lineCount, relative]);
  return viewportRef;
};

/** The line and the time under the pointer, on a relative x axis. */
export interface Hovered extends TraceKey {
  /** The time of the nearest sample of the line. */
  time: TimeStamp;
}

export interface LinePlotProps extends FrameProps {
  /** Whether the plot takes edits, undo and redo included. */
  editable?: boolean;
  /** The plot's ranges, in order. */
  ranges?: RangeSpec[];
  enableTooltip?: boolean;
  enableMeasure?: boolean;
  measureMode?: measure.Mode;
  onMeasureModeChange?: (mode: measure.Mode) => void;
  /** The view when the plot mounts. A new one resets the plot to it. */
  initialView?: ViewportProps["initial"];
  viewportGestures?: Viewport.Gestures;
  rangeProviderProps?: Range.ProviderProps;
  onSelectRule?: (key: string) => void;
  /**
   * The keys of the stored lines that do not show. On a relative x axis, a hidden line
   * does not show in any range.
   */
  hiddenLines?: Set<string>;
  /** The keys of the ranges that do not show on a relative x axis. */
  hiddenRanges?: Set<string>;
  /** The keys (see traceKey) of the lines of one range that do not show. */
  hiddenTraces?: Set<string>;
  /**
   * Called when the user toggles a legend entry: a stored line on an absolute x axis,
   * or a line of one range (see traceKey) on a relative axis.
   */
  onLineVisibleChange?: (key: string, visible: boolean, isolated: boolean) => void;
  onRangeVisibleChange?: (key: string, visible: boolean, isolated: boolean) => void;
  onRangeColorChange?: BaseLegendProps["onRangeColorChange"];
  /** Called with the line under the pointer on a relative x axis, or null. */
  onHoveredChange?: (hovered: Hovered | null) => void;
}

/** @returns the line and range of a key from traceKey, or null if no range matches. */
export const parseTraceKey = (
  key: string,
  ranges: Pick<RangeSpec, "key">[],
): TraceKey | null => {
  const range = ranges.find((r) => key.endsWith(`/${r.key}`));
  if (range == null) return null;
  return { line: key.slice(0, -range.key.length - 1), range: range.key };
};

interface HoverParams {
  relative: boolean;
  ranges: RangeSpec[];
  hiddenLines?: Set<string>;
  hiddenRanges?: Set<string>;
  hiddenTraces?: Set<string>;
}

// parseHover reads the key of a legend entry: a line on an absolute axis, and a range
// or a line of a range on a relative one. An entry that draws nothing is no hover.
const parseHover = (
  key: string | null,
  { relative, ranges, hiddenLines, hiddenRanges, hiddenTraces }: HoverParams,
): Hover | null => {
  if (key == null) return null;
  if (!relative) return hiddenLines?.has(key) === true ? null : { line: key };
  const hover: Hover | null = ranges.some((r) => r.key === key)
    ? { range: key }
    : parseTraceKey(key, ranges);
  const range = ranges.find((r) => r.key === hover?.range);
  if (hover == null || range?.zero == null || hiddenRanges?.has(range.key) === true)
    return null;
  if (hover.line == null) return hover;
  if (hiddenLines?.has(hover.line) === true || hiddenTraces?.has(key) === true)
    return null;
  return hover;
};

// linesOf returns the stored lines of the legend entries of keys.
const linesOf = (
  keys: ReadonlySet<string> | null,
  { relative, ranges }: Pick<HoverParams, "relative" | "ranges">,
): ReadonlySet<string> | null => {
  if (keys == null || !relative) return keys;
  return new Set([...keys].flatMap((key) => parseTraceKey(key, ranges)?.line ?? []));
};

// isCompared returns whether two or more ranges draw on a relative axis. A hidden range
// counts, so an eye recolors no line.
const isCompared = (ranges: RangeSpec[]): boolean =>
  ranges.filter((r) => r.zero != null).length > 1;

const legendRanges = (ranges: RangeSpec[]): BaseLegendProps["ranges"] =>
  ranges.map((r) => ({
    key: r.key,
    name: r.label ?? r.key,
    color: r.color,
    pickedColor: r.pickedColor,
    zero: r.zero,
    start:
      r.customZero === true && r.window.variant === "static"
        ? TimeStamp.z.parse(r.window.timeRange.start)
        : undefined,
  }));

const fetchingMessage = (ranges: RangeSpec[] | undefined): string | undefined => {
  if (ranges == null || ranges.length === 0) return undefined;
  const windows = ranges.map((r) => r.window);
  const now = TimeStamp.now();
  // A range that still runs counts the time it has run, and one that has not started
  // counts none.
  const past = new TimeRange(TimeStamp.ZERO, now);
  const spans = windows.map((w) => resolveWindow(w, now).boundBy(past).span);
  const longest = spans.reduce((a, b) => (b.greaterThan(a) ? b : a));
  if (longest.isZero) return undefined;
  return `Fetching ${longest.toString("semantic")} of data`;
};

export const LinePlot = ({
  editable = true,
  ranges: propsRanges = [],
  enableTooltip = true,
  enableMeasure = false,
  measureMode,
  onMeasureModeChange,
  initialView,
  onViewportChange,
  viewportGestures,
  rangeProviderProps,
  onSelectRule,
  hiddenLines,
  hiddenRanges,
  hiddenTraces,
  onLineVisibleChange,
  onRangeVisibleChange,
  onRangeColorChange,
  onHoveredChange,
  children,
  ref,
  ...rest
}: LinePlotProps): ReactElement => {
  const key = useKey();
  const xAxisKeys = useXAxisKeys({ key });
  const x1 = useXAxis({ key, axisKey: "x1" });
  const relative = isRelative(x1);
  // With no ranges to compare, the color and the hover tell the channels apart.
  const byChannel = relative && !isCompared(propsRanges);
  const ranges = byChannel
    ? propsRanges.map((r) => ({ ...r, color: undefined }))
    : propsRanges;
  const viewportRef = useViewportReset({ key, relative });
  const [hoverKey, setHoverKey] = useState<string | null>(null);
  const handleTooltipHover = (found: tooltip.Hovered | null): void => {
    const trace = found == null ? null : parseTraceKey(found.key, ranges);
    const zero = ranges.find((r) => r.key === trace?.range)?.zero;
    onHoveredChange?.(
      trace == null || zero == null || found == null
        ? null
        : { ...trace, time: zero.add(BigInt(Math.round(found.x))) },
    );
  };
  const hover = parseHover(hoverKey, {
    relative,
    ranges,
    hiddenLines,
    hiddenRanges,
    hiddenTraces,
  });
  const focused = linesOf(Problem.useFocused(), { relative, ranges });
  const plotDropProps = usePlotDrop(key, editable);
  return (
    <Frame
      ref={ref}
      viewportRef={viewportRef}
      loadingMessage={fetchingMessage(ranges)}
      onViewportChange={onViewportChange}
      tracksPointer={enableTooltip || enableMeasure}
      {...rest}
    >
      <HoverContext value={{ hover, byChannel, hiddenRanges, hiddenTraces, focused }}>
        {xAxisKeys.map((xAxisKey) => (
          <XAxis
            key={xAxisKey}
            pKey={key}
            axisKey={xAxisKey}
            editable={editable}
            ranges={ranges}
            hiddenLines={hiddenLines}
            onSelectRule={onSelectRule}
            rangeProviderProps={rangeProviderProps}
          />
        ))}
      </HoverContext>
      <Legend
        pKey={key}
        editable={editable}
        onLineVisibleChange={onLineVisibleChange}
        ranges={relative ? legendRanges(ranges) : undefined}
        hiddenRanges={hiddenRanges}
        onRangeVisibleChange={onRangeVisibleChange}
        onRangeColorChange={onRangeColorChange}
        onHoverChange={setHoverKey}
        focused={focused}
      />
      <Title pKey={key} editable={editable} />
      {editable && <UndoRedo pKey={key} />}
      <BaseViewport
        initial={initialView}
        gestures={viewportGestures}
        ref={viewportRef}
        {...plotDropProps}
      >
        {enableTooltip && (
          <Tooltip.Tooltip
            relative={relative}
            onHoveredChange={relative ? handleTooltipHover : undefined}
          />
        )}
        {enableMeasure && (
          <Measure.Measure
            mode={measureMode}
            onModeChange={onMeasureModeChange}
            relative={relative}
          />
        )}
        {children}
      </BaseViewport>
    </Frame>
  );
};
