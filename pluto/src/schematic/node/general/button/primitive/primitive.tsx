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
import type { color } from "@synnaxlabs/x";
import type { CSSProperties, MouseEventHandler, ReactElement } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Label } from "@/schematic/node/common/label";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";
import { Button as BaseButton } from "@/vis/button";

interface ButtonProps
  extends
    Pick<BaseButton.ButtonProps, "canAsk" | "onAskingChange">,
    Partial<
      Pick<
        schematic.ButtonNodeConfig,
        "orientation" | "size" | "mode" | "onClickDelay" | "confirmRequired"
      >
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
  onClickDelay,
  confirmRequired,
  canAsk,
  onAskingChange,
  disabled,
}: ButtonProps): ReactElement => {
  const style: CSSProperties = {
    textAlign: label == null ? undefined : Label.TEXT_ALIGNS[label.align],
    maxInlineSize: label?.maxInlineSize,
  };
  return (
    <Primitive.Div orientation={orientation}>
      <BaseButton.Button
        className={CSS.B("symbol-button")}
        style={style}
        fillColor={fillColor}
        mode={mode}
        onClickDelay={onClickDelay}
        confirmRequired={confirmRequired}
        name={text}
        canAsk={canAsk}
        onAskingChange={onAskingChange}
        onClick={onClick}
        onMouseDown={onMouseDown}
        onMouseUp={onMouseUp}
        disabled={disabled}
        size={size}
        level={nodeSize.LEVELS[size]}
        direction={label?.direction}
      >
        {text}
      </BaseButton.Button>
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
