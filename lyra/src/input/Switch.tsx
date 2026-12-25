// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/Switch.css";

import { TimeSpan } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { CSS } from "@/css";
import { useHold } from "@/hooks";
import { Boolean, type BooleanProps } from "@/input/Boolean";

/** Props for {@link Switch}. */
export interface SwitchProps extends Omit<BooleanProps, "inputType"> {
  /** Draws the knob in the middle, for a device whose state is not known. */
  indeterminate?: boolean;
  /**
   * Holds onChange until the switch has been held this long. The knob crosses the
   * switch meanwhile, and goes back on an early release. A number is milliseconds.
   */
  onClickDelay?: number | TimeSpan;
}

const DELAY = CSS.variable("switch-delay");

const ignoreChange = (): void => {};

/** A boolean input drawn as a sliding switch. Use it for a setting that takes effect
 * at once. */
export const Switch = ({
  onClickDelay = 0,
  onChange,
  className,
  style,
  ...rest
}: SwitchProps): ReactElement => {
  const hold = useHold<HTMLInputElement>({
    onClick: () => onChange?.(rest.value !== true),
    onClickDelay: TimeSpan.fromMilliseconds(onClickDelay),
    disabled: rest.disabled,
  });
  if (hold.delay.isZero)
    return (
      <Boolean
        {...rest}
        inputType="switch"
        onChange={onChange}
        className={className}
        style={style}
      />
    );
  const heldStyle = { ...style, [DELAY]: `${hold.delay.seconds}s` };
  return (
    <Boolean
      {...rest}
      inputType="switch"
      onChange={ignoreChange}
      onMouseDown={hold.onMouseDown}
      className={CSS.cls(hold.pressed && CSS.M("held"), className)}
      style={heldStyle}
    />
  );
};
