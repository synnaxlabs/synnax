// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/button/Button.css";

import { Button as Base } from "@synnaxlabs/lyra/button";
import { color } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement } from "react";

import { CSS } from "@/css";
import { usePress, type UsePressProps } from "@/vis/button/usePress";

const COLOR = CSS.variable("symbol-color");

export interface ButtonProps
  extends
    UsePressProps,
    Omit<Base.ButtonProps, keyof UsePressProps | "variant" | "color"> {
  /** fillColor is the color of the button. It is the primary color without one. */
  fillColor?: color.Crude;
}

/** Button sends a command on a press, in its mode. */
export const Button = ({
  mode,
  onClickDelay,
  disabled,
  onClick,
  onMouseDown,
  onMouseUp,
  fillColor,
  className,
  style,
  ...rest
}: ButtonProps): ReactElement => {
  const press = usePress({
    mode,
    onClickDelay,
    disabled,
    onClick,
    onMouseDown,
    onMouseUp,
  });
  const mergedStyle: CSSProperties = { [COLOR]: color.rgbaString(fillColor), ...style };
  return (
    <Base.Button
      {...rest}
      {...press}
      variant="filled"
      disabled={disabled}
      className={CSS.cls(CSS.symbolColored, CSS.B("command-button"), className)}
      style={mergedStyle}
    />
  );
};
