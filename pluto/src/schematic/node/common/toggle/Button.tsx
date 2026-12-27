// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/common/primitive/primitive.css";

import { useHold } from "@synnaxlabs/lyra/hooks";
import type { CrudeTimeSpan } from "@synnaxlabs/x";
import type { ComponentPropsWithRef, ReactElement } from "react";

import { CSS } from "@/css";
import { Primitive } from "@/schematic/node/common/primitive";
import { Diagram } from "@/vis/diagram";

export interface ButtonBaseProps extends Omit<
  ComponentPropsWithRef<"button">,
  "value"
> {
  onClickDelay?: CrudeTimeSpan;
}

export interface ButtonProps extends ButtonBaseProps, Primitive.OrientableProps {}

export const Button = ({
  className,
  orientation = "left",
  onClickDelay = 0,
  onClick,
  onMouseDown,
  disabled,
  style,
  children,
  ...rest
}: ButtonProps): ReactElement => {
  // The ports of a symbol are in its button and take presses while a person edits.
  const { editable } = Diagram.useContext();
  const hold = useHold<HTMLButtonElement>({
    onClick: editable ? undefined : onClick,
    onMouseDown,
    onClickDelay,
    disabled: disabled || editable,
  });
  const delayed = !hold.delay.isZero;

  const pStyle = delayed
    ? { ...style, [Primitive.TOGGLE_DELAY]: `${hold.delay.seconds.toString()}s` }
    : style;

  return (
    <button
      className={CSS.cls(
        CSS.B("symbol-primitive"),
        CSS.B("symbol-primitive-toggle"),
        delayed && CSS.BM("symbol-primitive-toggle", "delayed"),
        orientation != null && CSS.loc(orientation),
        hold.pressed && CSS.M("pressed"),
        className,
      )}
      onClick={hold.onClick}
      onMouseDown={hold.onMouseDown}
      disabled={disabled}
      style={pStyle}
      {...rest}
    >
      <Primitive.HoldFill value={delayed}>{children}</Primitive.HoldFill>
    </button>
  );
};
