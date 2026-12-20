// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/value/value.css";

import type { schematic } from "@synnaxlabs/client";
import { Text } from "@synnaxlabs/lyra/text";
import { color, type dimensions, type text } from "@synnaxlabs/x";
import type { ComponentPropsWithRef, ReactElement, ReactNode } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";

export interface BoxProps
  extends
    Omit<ComponentPropsWithRef<"div">, "color" | "content">,
    Pick<schematic.ValueNodeConfig, "units" | "inlineSize"> {
  strokeColor?: color.Crude;
  dimensions?: dimensions.Dimensions;
  unitsLevel?: text.Level;
  /** content shows in the box. A value drawn on the canvas has none. */
  content?: ReactNode;
}

/** Box is the box of a value and its units, with no connection points. */
export const Box = ({
  className,
  style,
  strokeColor,
  dimensions,
  units,
  unitsLevel = "small",
  content,
  children,
  inlineSize = 80,
  ...rest
}: BoxProps): ReactElement => {
  const symbolColor = color.rgbaString(strokeColor);
  return (
    <div
      className={CSS.cls(
        CSS.B("value"),
        CSS.symbolColored,
        CSS.B("symbol-readout"),
        symbolColor != null && CSS.M("colored"),
        className,
      )}
      style={{
        [Primitive.SYMBOL_COLOR]: symbolColor,
        height: dimensions?.height,
        ...style,
      }}
      {...rest}
    >
      <div
        className={CSS.BE("value", "content")}
        style={{
          minWidth: dimensions?.width,
          inlineSize,
          maxWidth: dimensions?.width,
        }}
      >
        {content}
      </div>
      {units.length > 0 && (
        <div className={CSS.cls(CSS.BE("value", "units"), CSS.M(unitsLevel))}>
          <Text.Text level={unitsLevel} color={9}>
            {units}
          </Text.Text>
        </div>
      )}
      {children}
    </div>
  );
};

interface ValueProps
  extends Omit<BoxProps, "content">, Pick<schematic.ValueNodeConfig, "orientation"> {}

export const Value = ({
  className,
  orientation,
  children,
  ...rest
}: ValueProps): ReactElement => (
  <Box
    {...rest}
    className={CSS.cls(CSS.B("symbol-primitive"), className)}
    content={children}
  >
    <Handle.Rectangle
      orientation={orientation}
      left={0}
      top={-2}
      right={100}
      bottom={102}
    />
  </Box>
);
