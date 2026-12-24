// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/button/button.css";

import type { schematic } from "@synnaxlabs/client";
import { Button as Base } from "@synnaxlabs/lyra/button";
import { color } from "@synnaxlabs/x";
import type { CSSProperties, MouseEventHandler, ReactElement } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Label } from "@/schematic/node/common/label";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Button as BaseButton } from "@/vis/button";

interface ButtonProps extends Partial<
  Pick<schematic.ButtonNodeConfig, "orientation" | "size" | "mode" | "onClickDelay">
> {
  label?: schematic.ButtonNodeConfig["label"];
  /** text is what the button reads. */
  text?: string;
  fillColor?: color.Crude;
  className?: string;
  disabled?: boolean;
  onClick?: MouseEventHandler<HTMLButtonElement>;
  onMouseDown?: MouseEventHandler<HTMLButtonElement>;
  onMouseUp?: () => void;
}

export const Button = ({
  onClick,
  onMouseDown,
  onMouseUp,
  orientation = "left",
  label,
  text,
  fillColor,
  size = "medium",
  mode = "fire",
  onClickDelay: delay,
  disabled,
}: ButtonProps): ReactElement => {
  const symbolColor = color.rgbaString(fillColor);
  const style: CSSProperties = {
    [Primitive.SYMBOL_COLOR]: symbolColor,
    textAlign: label == null ? undefined : Label.TEXT_ALIGNS[label.align],
    maxInlineSize: label?.maxInlineSize,
  };
  const press = BaseButton.usePress({
    mode,
    onClickDelay: delay,
    disabled,
    onClick,
    onMouseDown,
    onMouseUp,
  });
  return (
    <Primitive.Div orientation={orientation}>
      <Base.Button
        variant="filled"
        className={CSS.cls(
          CSS.symbolColored,
          CSS.B("symbol-button"),
          disabled === true && CSS.BM("symbol-button", "disabled"),
        )}
        style={style}
        {...press}
        disabled={disabled}
        size={size}
        level={nodeSize.LEVELS[size]}
        direction={label?.direction}
      >
        {text}
      </Base.Button>
      <Handle.Rectangle
        orientation={orientation}
        left={0}
        top={0}
        right={100}
        bottom={100}
      />
    </Primitive.Div>
  );
};
