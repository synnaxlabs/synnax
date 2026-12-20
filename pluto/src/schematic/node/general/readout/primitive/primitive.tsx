// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/readout/readout.css";

import { Component } from "@synnaxlabs/lyra/component";
import { Text } from "@synnaxlabs/lyra/text";
import { box, color, type location, text, xy } from "@synnaxlabs/x";
import type {
  ComponentPropsWithRef,
  CSSProperties,
  ReactElement,
  ReactNode,
  Ref,
} from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { size } from "@/schematic/node/common/size";

const FILL = CSS.variable("readout-fill");

const heightOf = (level: text.Level): number => Component.HEIGHTS[size.BY_LEVEL[level]];

/** The width of the clear border that a diagram puts around each node. */
export const NODE_BORDER = 1;

/** @returns where the canvas draws the number of a readout at position. */
export const numberBox = (position: xy.XY, level: text.Level, width: number): box.Box =>
  box.construct(xy.translateY(position, NODE_BORDER), {
    width,
    height: heightOf(level),
  });

export interface BoxProps extends Omit<ComponentPropsWithRef<"div">, "color"> {
  level: text.Level;
  /** The width of the content, which leaves out the border and the units. */
  width?: number;
  /** The names that the box can show. The box widens to hold the longest. */
  names?: string[];
  units?: string;
  /** Tints the box and its border. */
  strokeColor?: color.Crude;
  /** Fills the content. A number that draws its own background passes none. */
  fillColor?: color.Crude;
  /** contentRef receives the element that the canvas draws text into. */
  contentRef?: Ref<HTMLDivElement>;
  /** The connection points, which sit outside the content. */
  handles?: ReactNode;
}

/**
 * Box is the box of a readout and its units, with no connection points. A number and
 * text draw in it on the canvas, and the children draw in it on the page.
 */
export const Box = ({
  className,
  style,
  level,
  width,
  names,
  units = "",
  strokeColor,
  fillColor,
  contentRef,
  handles,
  children,
  ...rest
}: BoxProps): ReactElement => {
  const symbolColor = color.rgbaString(strokeColor);
  const unitsLevel = text.downLevel(level);
  const contentStyle: CSSProperties = {
    [FILL]: color.hex(fillColor),
    minWidth: width,
    maxWidth: names == null ? width : undefined,
  };
  return (
    <div
      className={CSS.cls(
        CSS.B("readout"),
        CSS.symbolColored,
        CSS.B("symbol-readout"),
        symbolColor != null && CSS.M("colored"),
        className,
      )}
      style={{
        [Primitive.SYMBOL_COLOR]: symbolColor,
        height: heightOf(level),
        ...style,
      }}
      {...rest}
    >
      <div
        ref={contentRef}
        className={CSS.cls(
          CSS.BE("readout", "content"),
          names != null && CSS.BEM("readout", "content", "named"),
        )}
        style={contentStyle}
      >
        {children}
        {names != null && (
          <Text.Text
            level={level}
            variant="numeric"
            className={CSS.BE("readout", "names")}
            data-names={names.join("\n")}
            aria-hidden
          />
        )}
      </div>
      {units.length > 0 && (
        <div className={CSS.BE("readout", "units")}>
          <Text.Text level={unitsLevel} weight={400} color={9}>
            {units}
          </Text.Text>
        </div>
      )}
      {handles}
    </div>
  );
};

export interface ReadoutProps extends Omit<BoxProps, "handles"> {
  orientation?: location.Outer;
}

/** Readout is a {@link Box} that lines connect to. */
export const Readout = ({
  className,
  orientation = "left",
  ...rest
}: ReadoutProps): ReactElement => (
  <Box
    {...rest}
    className={CSS.cls(CSS.B("symbol-primitive"), className)}
    handles={
      <Handle.Rectangle
        orientation={orientation}
        left={0}
        top={-2}
        right={100}
        bottom={102}
      />
    }
  />
);
