// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/lineplot/Axis.css";

import { Flex } from "@synnaxlabs/lyra/flex";
import { useUniqueKey } from "@synnaxlabs/lyra/hooks";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { Text } from "@synnaxlabs/lyra/text";
import { direction, type location, type text } from "@synnaxlabs/x";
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

export interface AxisProps
  extends
    PropsWithChildren,
    Omit<z.input<typeof lineplot.xAxisStateZ>, "position">,
    Omit<Flex.BoxProps, "color">,
    Aether.ComponentProps {
  label?: string;
  labelLevel?: text.Level;
  labelDirection?: direction.Direction;
  onLabelChange?: (label: string) => void;
}

export const axisFactory = (dir: direction.Direction): FC<AxisProps> => {
  const defaultLocation = dir === "x" ? "bottom" : "left";
  const aetherType = dir === "x" ? lineplot.XAxis.TYPE : lineplot.YAxis.TYPE;
  const cssClass = `${dir}-axis`;
  const C = ({
    aetherKey,
    children,
    location = defaultLocation,
    label = "",
    labelLevel = "small",
    labelDirection = dir,
    onLabelChange,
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
    const showLabel = (label?.length ?? 0) > 0;
    const cKey = useUniqueKey(aetherKey);

    const aetherProps = useMemoDeepEqual({
      location,
      showGrid,
      type,
      bounds,
      axisKey,
      label,
      labelLevel,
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
    const { toggleBreak, track } = useContext(component);
    const handleClick = (e: MouseEvent<HTMLDivElement>) => {
      // Only x1 holds breaks, and its marks sit on the ticks, not on the label.
      if (
        dir === "x" &&
        axisKey === "x1" &&
        onTicks(e, location, track(trackKey)?.ticks ?? 0)
      )
        toggleBreak(e.clientX, "axis");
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
          {showLabel && (
            <Text.MaybeEditable
              className={CSS.cls(CSS.BE("axis", "label"), CSS.dir(labelDirection))}
              value={label}
              onChange={onLabelChange}
              level={labelLevel}
            />
          )}
        </Flex.Box>
        <Aether.Composite path={path}>{children}</Aether.Composite>
      </>
    );
  };
  C.displayName = `${dir.toUpperCase()}Axis`;
  return C;
};

// onTicks returns whether a click lands on the ticks of an x axis of size pixels, which
// sit next to the plot.
const onTicks = (
  e: MouseEvent<HTMLDivElement>,
  loc: location.Outer,
  size: number,
): boolean => {
  const { top, bottom } = e.currentTarget.getBoundingClientRect();
  return loc === "top" ? bottom - e.clientY <= size : e.clientY - top <= size;
};

export const XAxis = axisFactory("x");
export const YAxis = axisFactory("y");
