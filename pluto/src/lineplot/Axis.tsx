// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/lineplot/Axis.css";

import {
  type color as clientColor,
  lineplot as clientLineplot,
  type text,
} from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useUniqueKey } from "@synnaxlabs/lyra/hooks";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Text as Base } from "@synnaxlabs/lyra/text";
import { direction } from "@synnaxlabs/x";
import {
  type FC,
  type MouseEvent,
  type PropsWithChildren,
  type ReactElement,
  useEffect,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { lineplot } from "@/lineplot/aether";
import { useContext, useGridEntry } from "@/lineplot/Frame";
import {
  type AxisUnits,
  type AxisUnitsSelectProps,
  otherUnitsText,
} from "@/lineplot/units";
import { Text } from "@/text";
import { Unit } from "@/unit";

const DEFAULT_LABEL_STYLE = clientLineplot.yAxisZ.shape.labelStyle.parse(undefined);

export interface AxisProps
  extends
    PropsWithChildren,
    Omit<z.input<typeof lineplot.xAxisStateZ>, "position" | "labelLook" | "units">,
    Omit<Flex.BoxProps, "color">,
    Aether.ComponentProps {
  label?: string;
  labelStyle?: text.Ref;
  /** The color of the label. Absent takes the color of the style, or of the theme. */
  labelColor?: clientColor.Ref;
  labelDirection?: direction.Direction;
  onLabelChange?: (label: string) => void;
  /** The units that the axis and its lines draw in. */
  units?: AxisUnits;
  /** Makes the unit of the axis a dropdown, on a plot that a person can edit. */
  unitsSelect?: AxisUnitsSelectProps;
}

const NO_UNITS: AxisUnits = { units: "", others: [] };

export const axisFactory = (dir: direction.Direction): FC<AxisProps> => {
  const defaultLocation = dir === "x" ? "bottom" : "left";
  const aetherType = dir === "x" ? lineplot.XAxis.TYPE : lineplot.YAxis.TYPE;
  const cssClass = `${dir}-axis`;
  const C = ({
    aetherKey,
    children,
    location = defaultLocation,
    label = "",
    labelStyle = DEFAULT_LABEL_STYLE,
    labelColor,
    labelDirection = dir,
    onLabelChange,
    units = NO_UNITS,
    unitsSelect,
    color,
    showGrid,
    type,
    bounds,
    className,
    tickSpacing,
    manualBounds,
    axisKey,
    style,
    onClick,
    ...rest
  }: AxisProps): ReactElement => {
    const showLabel = label.length > 0;
    const showUnits = units.units !== "";
    const othersText = otherUnitsText(units);
    const cKey = useUniqueKey(aetherKey);
    const labelLook = Text.useLook(labelStyle, labelColor);
    const labelProps = Text.usePageProps(labelLook);

    const aetherProps = useMemoDeepEqual({
      location,
      showGrid,
      type,
      bounds,
      axisKey,
      label,
      units: units.units,
      unitsText: `${units.units}${othersText}`,
      labelLook,
      labelDirection,
      tickSpacing,
      manualBounds,
    });

    const [{ path }, , setState] = Aether.use({
      aetherKey: cKey,
      type: aetherType,
      schema: lineplot.baseAxisStateZ,
      initialState: aetherProps,
    });

    useEffect(() => setState((state) => ({ ...state, ...aetherProps })), [aetherProps]);

    const component = `LinePlot.${dir.toUpperCase()}Axis`;
    const trackKey = `${aetherType}-${cKey}`;
    const gridStyle = useGridEntry(
      { loc: location, key: trackKey, order: lineplot.frame.AXIS_ORDER },
      component,
    );
    const { breaksShown, whenPicked, toggleBreak } = useContext(component);
    // Only x1 holds breaks, so only a click on its ticks can meet the mark of one.
    const holdsBreaks = dir === "x" && axisKey === "x1";
    const handleClick = (e: MouseEvent<HTMLDivElement>) => {
      if (holdsBreaks && breaksShown)
        whenPicked((picked) => {
          if (picked?.variant === "break") toggleBreak(picked.lower);
        });
      onClick?.(e);
    };

    const axisStyle = { ...style, ...gridStyle };

    return (
      <>
        <Flex.Box
          className={CSS.cls(
            className,
            CSS.B("axis"),
            CSS.B(cssClass),
            CSS.loc(location),
          )}
          style={axisStyle}
          align="center"
          justify={location !== "left" ? "end" : "start"}
          direction={direction.swap(dir)}
          onClick={handleClick}
          {...rest}
        >
          <div className={CSS.cls(CSS.BE("axis", "label"), CSS.dir(labelDirection))}>
            {showLabel && (
              <Base.MaybeEditable
                value={label}
                onChange={onLabelChange}
                {...labelProps}
              />
            )}
            {showUnits && (
              <Base.Text
                {...labelProps}
                color={9}
                el="div"
                className={CSS.BE("axis", "units")}
              >
                {unitsSelect == null ? (
                  units.units
                ) : (
                  <Unit.Select {...unitsSelect} inline />
                )}
                {othersText}
              </Base.Text>
            )}
          </div>
        </Flex.Box>
        <Aether.Composite path={path}>{children}</Aether.Composite>
      </>
    );
  };
  C.displayName = `${dir.toUpperCase()}Axis`;
  return C;
};

export const XAxis = axisFactory("x");
export const YAxis = axisFactory("y");
