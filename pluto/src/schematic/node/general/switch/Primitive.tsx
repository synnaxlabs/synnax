// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/node/general/switch/switch.css";

import { useHold } from "@synnaxlabs/lyra/hooks";
import { Input as BaseInput } from "@synnaxlabs/lyra/input";
import { blockActivation } from "@synnaxlabs/lyra/util";
import { color, location } from "@synnaxlabs/x";
import { type CSSProperties, type MouseEventHandler, type ReactElement } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Primitive } from "@/schematic/node/common/primitive";
import { type Toggle } from "@/schematic/node/common/toggle";

const SWITCH_SCALE = CSS.variable("switch-scale");

export interface Props
  extends Omit<Toggle.ButtonProps, "onClick" | "onMouseDown">, Primitive.SVGBasedProps {
  onClick?: MouseEventHandler<HTMLElement>;
}

export const Switch = ({
  enabled = false,
  onClick,
  onClickDelay,
  orientation = "left",
  strokeColor: colorVal,
  scale = 1,
  disabled,
}: Props): ReactElement => {
  const colorVar = color.rgbaString(colorVal);
  const hold = useHold<HTMLElement>({ onClick, onClickDelay, disabled });
  const delayed = !hold.delay.isZero;
  const style: CSSProperties = {
    [SWITCH_SCALE]: Primitive.resolveScale(scale),
    [Primitive.SYMBOL_COLOR]: colorVar,
    ...(delayed && {
      [Primitive.TOGGLE_DELAY]: `${hold.delay.seconds.toString()}s`,
    }),
  };
  return (
    <Primitive.Div
      orientation={orientation}
      className={CSS.cls(
        colorVar != null && CSS.symbolColored,
        colorVar != null && CSS.BM("switch-symbol", "colored"),
        delayed && CSS.BM("switch-symbol", "delayed"),
        hold.pressed && CSS.M("pressed"),
        CSS.dir(location.direction(orientation)),
      )}
      style={style}
    >
      <BaseInput.Switch
        value={enabled}
        disabled={disabled}
        // The input covers the switch, so the press lands on it, not on the wrapper.
        onMouseDown={hold.onMouseDown}
        onClick={hold.onClick}
        onChange={() => {}}
        // The diagram's key guard lets inputs through, so the checkbox blocks its own.
        onKeyDown={blockActivation}
        onKeyUp={blockActivation}
      />
      <Handle.Linear orientation={orientation} left={0} right={100} />
    </Primitive.Div>
  );
};
