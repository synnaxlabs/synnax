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
import { direction, type text } from "@synnaxlabs/x";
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
import { Canvas } from "@/vis/canvas";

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
    const { breaksShown, hoveredBreak, toggleBreak } = useContext(component);
    // Only x1 holds breaks, so only its pointer can find the mark of one, and only
    // while it shows one.
    const holdsBreaks = dir === "x" && axisKey === "x1";
    const pointerRef = Canvas.usePointer(path, holdsBreaks && breaksShown);
    const handleClick = (e: MouseEvent<HTMLDivElement>) => {
      if (holdsBreaks && hoveredBreak != null) toggleBreak(hoveredBreak);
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
          ref={holdsBreaks ? pointerRef : undefined}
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

export const XAxis = axisFactory("x");
export const YAxis = axisFactory("y");
