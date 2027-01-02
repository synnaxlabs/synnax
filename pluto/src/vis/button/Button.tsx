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
import { type CSSProperties, type ReactElement, useEffect, useState } from "react";

import { CSS } from "@/css";
import { usePress, type UsePressProps } from "@/vis/button/usePress";
import { Command } from "@/vis/command";

const COLOR = CSS.variable("symbol-color");

export interface ButtonProps
  extends
    UsePressProps,
    Omit<Base.ButtonProps, keyof UsePressProps | "variant" | "color" | "ref"> {
  /** fillColor is the color of the button. It is the primary color without one. */
  fillColor?: color.Crude;
  /** name is what the confirm calls the button. */
  name?: string;
  /** canAsk returns false when a press must not open the confirm. */
  canAsk?: () => boolean;
  /** onAskingChange tells whether the confirm is open. */
  onAskingChange?: (asking: boolean) => void;
}

/** Button sends a command on a press, in its mode, or once a person confirms it. */
export const Button = ({
  mode,
  onClickDelay,
  disabled,
  confirmRequired = false,
  name = "",
  canAsk = () => true,
  onAskingChange,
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
    confirmRequired,
    onClick,
    onMouseDown,
    onMouseUp,
  });
  const asks = confirmRequired && mode !== "momentary" && disabled !== true;
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);
  const [asking, setAsking] = useState(false);
  // A confirm that closed because the button changed does not open again by itself.
  if (asking && !asks) setAsking(false);
  useEffect(() => onAskingChange?.(asking), [asking, onAskingChange]);
  const ask = (): void => {
    if (canAsk()) setAsking(true);
  };
  const mergedStyle: CSSProperties = { [COLOR]: color.rgbaString(fillColor), ...style };
  return (
    <>
      <Base.Button
        {...rest}
        {...press}
        onClick={asks ? ask : press.onClick}
        ref={setAnchor}
        variant="filled"
        disabled={disabled}
        className={CSS.cls(CSS.symbolColored, CSS.B("command-button"), className)}
        style={mergedStyle}
      />
      {asks && (
        <Command.Confirm
          name={name}
          visible={asking}
          onVisibleChange={setAsking}
          anchor={anchor}
          onConfirm={press.onClick}
        />
      )}
    </>
  );
};
