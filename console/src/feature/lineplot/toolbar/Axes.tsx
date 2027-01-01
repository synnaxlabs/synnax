// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type color, lineplot, type text } from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Input } from "@synnaxlabs/lyra/input";
import { Tabs } from "@synnaxlabs/lyra/tabs";
import { Theming } from "@synnaxlabs/lyra/theming";
import { Direction, LinePlot, Properties, Text, Unit } from "@synnaxlabs/pluto";
import type { closedBounds } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import { CSS } from "@/platform/css";

export const Axes = (): ReactElement => {
  const axisKeys = LinePlot.useAxisKeys();
  return (
    <Properties.Rail
      tabs={axisKeys.map((key) => ({
        key,
        name: LinePlot.axisLabel(key),
        icon: LinePlot.axisIcon(key),
      }))}
      initialValue={axisKeys[0]}
    >
      {axisKeys.map((key) => (
        <Tabs.Content key={key} itemKey={key}>
          <LinePlotAxisControls axisKey={key} />
        </Tabs.Content>
      ))}
    </Properties.Rail>
  );
};

export interface LinePlotAxisControlsProps {
  axisKey: lineplot.AxisKey;
}

const DEFAULT_TICK_SPACING = lineplot.xAxisZ.shape.tickSpacing.parse(undefined);

const AXES_BOUNDS_DRAG_SCALE = { x: 0.1, y: 0.1 };

const tickSpacingBounds = ({ shape }: lineplot.XAxisZ | lineplot.YAxisZ) => ({
  lower: shape.tickSpacing.unwrap().minValue ?? -Infinity,
  upper: 200,
});

const X_TICK_SPACING_BOUNDS = tickSpacingBounds(lineplot.xAxisZ);
const Y_TICK_SPACING_BOUNDS = tickSpacingBounds(lineplot.yAxisZ);

type Edge = keyof closedBounds.ClosedBounds;

/**
 * @returns the bounds after setting the edge manually, or undefined when the other edge
 * is manual and the pair would not hold a lower below its upper. An auto edge means
 * nothing to the plot, so it takes any value that keeps the pair valid.
 */
const setManualEdge = (
  { bounds, manualBounds }: lineplot.XAxis | lineplot.YAxis,
  edge: Edge,
  value: number,
): closedBounds.ClosedBounds | undefined => {
  const next = {
    lower: bounds?.lower ?? value,
    upper: bounds?.upper ?? value,
    [edge]: value,
  };
  if (next.lower < next.upper) return next;
  if (edge === "lower" ? manualBounds.upper : manualBounds.lower) return undefined;
  return edge === "lower"
    ? { lower: value, upper: value + step(value) }
    : { lower: value - step(value), upper: value };
};

// A step of 1 is lost above 2^53, which nanosecond timestamps pass.
const step = (value: number): number =>
  Math.max(1, Math.abs(value) * 2 * Number.EPSILON);

/** @returns the bounds after returning the given edge to auto. */
const setAutoEdge = (
  { bounds, manualBounds }: lineplot.XAxis | lineplot.YAxis,
  edge: Edge,
): { bounds?: closedBounds.ClosedBounds; manualBounds: lineplot.ManualBounds } => {
  const nextManual = { ...manualBounds, [edge]: false };
  if (!nextManual.lower && !nextManual.upper) return { manualBounds: nextManual };
  return { bounds, manualBounds: nextManual };
};

const EDGES: Edge[] = ["lower", "upper"];

const LABELS: Record<Edge, string> = { lower: "Lower bound", upper: "Upper bound" };

const REFUSALS: Record<Edge, string> = {
  lower: "Lower bound must be below the upper bound",
  upper: "Upper bound must be above the lower bound",
};

interface BoundInputProps {
  edge: Edge;
  value: number;
  manual: boolean;
  /** Whether the last value typed in the field was refused. */
  refused: boolean;
  onChange: (value: number) => void;
  onAuto: () => void;
}

// An auto bound lives only in the plot, so the field shows no number while auto.
const BoundInput = ({
  edge,
  value,
  manual,
  refused,
  onChange,
  onAuto,
}: BoundInputProps): ReactElement => (
  <Input.Item
    label={LABELS[edge]}
    className={CSS.BE("line-plot", "toolbar", "axes-number")}
    status={refused ? "error" : undefined}
    helpText={refused ? REFUSALS[edge] : undefined}
  >
    <Input.Numeric
      status={refused ? "error" : undefined}
      value={manual ? value : undefined}
      placeholder="Enter a value to override"
      endContent={manual ? undefined : <Input.AutoBadge />}
      onChange={onChange}
      onClear={onAuto}
      resetValue={0}
      dragScale={AXES_BOUNDS_DRAG_SCALE}
    >
      {manual && <Input.AutoButton onClick={onAuto} />}
    </Input.Numeric>
  </Input.Item>
);

const LinePlotAxisControls = ({ axisKey }: LinePlotAxisControlsProps): ReactElement => {
  const dispatch = LinePlot.useSingleDispatch();
  const axis = LinePlot.useAxis({ axisKey });
  const { units } = LinePlot.useAxisUnits({ axisKey });
  const unitsSelect = LinePlot.useAxisUnitsSelect({ axisKey });
  const textColor = Theming.use().colors.text;
  const [refused, setRefused] = useState<Edge | null>(null);

  const handleLabelChange: Input.Control<string>["onChange"] = (value) =>
    dispatch(lineplot.setAxisLabel({ key: axisKey, label: value }));

  const handleBoundChange =
    (edge: Edge): Input.Control<number>["onChange"] =>
    (value) => {
      const bounds = setManualEdge(axis, edge, value);
      if (bounds == null) return setRefused(edge);
      setRefused(null);
      dispatch([
        ...LinePlot.pinAxisUnits(axisKey, units),
        lineplot.setAxisBounds({
          key: axisKey,
          bounds,
          manualBounds: { ...axis.manualBounds, [edge]: true },
        }),
      ]);
    };

  const handleAutoBoundEnable = (edge: Edge) => (): void => {
    setRefused(null);
    dispatch(lineplot.setAxisBounds({ key: axisKey, ...setAutoEdge(axis, edge) }));
  };

  const handleLabelDirectionChange: Input.Control<"x" | "y">["onChange"] = (value) =>
    dispatch(lineplot.setAxisLabelDirection({ key: axisKey, labelDirection: value }));

  const handleTickSpacingChange: Input.Control<number>["onChange"] = (value) =>
    dispatch(lineplot.setAxisTickSpacing({ key: axisKey, tickSpacing: value }));

  const handleLabelStyleChange = (labelStyle: text.Ref, color?: color.Ref): void =>
    dispatch([
      lineplot.setAxisLabelStyle({ key: axisKey, labelStyle }),
      ...(color == null
        ? []
        : [lineplot.setAxisLabelColor({ key: axisKey, labelColor: color })]),
    ]);

  const handleLabelColorChange = (labelColor?: color.Ref): void =>
    dispatch(lineplot.setAxisLabelColor({ key: axisKey, labelColor }));

  return (
    <Flex.Box y className={CSS.BE("line-plot", "toolbar", "axes")} gap="small">
      <Flex.Box x>
        {EDGES.map((edge) => (
          <BoundInput
            key={edge}
            edge={edge}
            value={axis.bounds?.[edge] ?? 0}
            manual={axis.manualBounds[edge]}
            refused={refused === edge}
            onChange={handleBoundChange(edge)}
            onAuto={handleAutoBoundEnable(edge)}
          />
        ))}
        <Input.Item
          label="Tick spacing"
          className={CSS.BE("line-plot", "toolbar", "axes-number")}
        >
          <Input.Numeric
            resetValue={DEFAULT_TICK_SPACING}
            dragScale={AXES_BOUNDS_DRAG_SCALE}
            bounds={axisKey === "x1" ? X_TICK_SPACING_BOUNDS : Y_TICK_SPACING_BOUNDS}
            integer
            value={axis.tickSpacing}
            onChange={handleTickSpacingChange}
            endContent="px"
          />
        </Input.Item>
      </Flex.Box>
      <Flex.Box x>
        <Input.Item label="Label" grow>
          <Input.Text
            placeholder={axisKey.toUpperCase()}
            value={axis.label}
            onChange={handleLabelChange}
          />
        </Input.Item>
        {units !== "" && (
          <Input.Item
            label="Units"
            className={CSS.BE("line-plot", "toolbar", "axes-units")}
          >
            <Unit.Select {...unitsSelect} />
          </Input.Item>
        )}
        {axis.key.startsWith("y") && (
          <Input.Item
            label="Label direction"
            className={CSS.BE("line-plot", "toolbar", "axes-label-direction")}
          >
            <Direction.Select
              value={axis.labelDirection}
              onChange={handleLabelDirectionChange}
            />
          </Input.Item>
        )}
        <Text.LookFields
          name="Label"
          value={axis.labelStyle}
          color={axis.labelColor}
          fallback={textColor}
          onChange={handleLabelStyleChange}
          onColorChange={handleLabelColorChange}
        />
      </Flex.Box>
    </Flex.Box>
  );
};
