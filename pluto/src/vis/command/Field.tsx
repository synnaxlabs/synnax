// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/command/Field.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { color, type CrudeTimeSpan, TimeSpan } from "@synnaxlabs/x";
import type { CSSProperties, PropsWithChildren, ReactElement } from "react";

import { CSS } from "@/css";

const COLOR = CSS.variable("symbol-color");
const WIDTH = CSS.variable("command-field-width");

/** The class of the input or select of a field, which takes the width of the field. */
export const FIELD_CONTROL_CLASS = CSS.BE("command-field", "control");

export interface FieldProps extends PropsWithChildren {
  /** dirty is true while the field shows a value that the channel does not hold. */
  dirty: boolean;
  /** fillColor tints the field. */
  fillColor?: color.Crude;
  /** width is the width of the field in px without its Set button. */
  width?: number;
  disabled?: boolean;
  className?: string;
}

/**
 * Field is the look of a field that sends a value to a command channel: an input or a
 * select joined to a Set button. Its other children stack under them.
 */
export const Field = ({
  dirty,
  fillColor,
  width,
  disabled = false,
  className,
  children,
}: FieldProps): ReactElement => {
  const tint = color.rgbaString(fillColor);
  const style: CSSProperties = {
    [COLOR]: tint,
    [WIDTH]: width && `${width}px`,
  };
  return (
    <Flex.Box
      y
      align="stretch"
      gap={0}
      style={style}
      className={CSS.cls(
        CSS.B("command-field"),
        CSS.symbolColored,
        tint != null && CSS.M("colored"),
        dirty && CSS.M("dirty"),
        disabled && CSS.M("disabled"),
        className,
      )}
    >
      {children}
    </Flex.Box>
  );
};

export interface SetButtonProps extends Omit<
  Button.ButtonProps,
  "variant" | "children" | "onClickDelay"
> {
  onClickDelay?: CrudeTimeSpan;
}

/** SetButton sends the value of a {@link Field}. */
export const SetButton = ({
  onClickDelay = 0,
  className,
  ...rest
}: SetButtonProps): ReactElement => (
  <Button.Button
    {...rest}
    variant="filled"
    className={CSS.cls(CSS.BE("command-field", "set"), className)}
    onClickDelay={new TimeSpan(onClickDelay)}
  >
    Set
  </Button.Button>
);

/** What a field that sends a value takes for any kind of value. */
export interface SendFieldProps<V>
  extends Omit<FieldProps, "dirty">, Pick<Button.ButtonProps, "size" | "level"> {
  /** onSend returns false when the value did not go out, which leaves it an edit. */
  onSend: (value: V) => boolean | void;
  onClickDelay?: CrudeTimeSpan;
  /** compact shows the Set button only while the field has an edit. */
  compact?: boolean;
}
