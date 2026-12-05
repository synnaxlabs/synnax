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
import { color, type CrudeTimeSpan, TimeSpan } from "@synnaxlabs/x";
import type { CSSProperties, MouseEventHandler, ReactElement } from "react";

import { CSS } from "@/css";
import { Handle } from "@/schematic/node/common/handle";
import { Label } from "@/schematic/node/common/label";
import { Primitive } from "@/schematic/node/common/primitive";
import { size as nodeSize } from "@/schematic/node/common/size";

const LEFT_BUTTON = 0;

// A context menu swallows a secondary press's release, so momentary would stay pressed.
const primaryOnly = (
  handler?: MouseEventHandler<HTMLButtonElement>,
): MouseEventHandler<HTMLButtonElement> | undefined =>
  handler == null
    ? undefined
    : (e) => {
        if (e.button === LEFT_BUTTON) handler(e);
      };

/** Plan is what each edge of a press of a button node runs. */
export interface Plan<H> {
  /** down runs when the press starts. */
  down?: H;
  /** up runs when the press ends. */
  up?: H;
  /** click runs when the press ends, or once the press has lasted delay. */
  click?: H;
  /** delay is how long a press lasts before click runs. Zero runs it at the end. */
  delay: TimeSpan;
}

/** The handlers of a button node, by the mouse event that runs each one. */
export interface PressHandlers<H> {
  onClick?: H;
  onMouseDown?: H;
  onMouseUp?: H;
}

/**
 * @returns what each edge of a press runs for a button node in mode. A pointer and a
 * control key press through the same plan. A disabled button runs nothing.
 */
export const pressPlan = <H,>(
  mode: schematic.ButtonMode,
  delay: CrudeTimeSpan,
  disabled: boolean,
  { onClick, onMouseDown, onMouseUp }: PressHandlers<H>,
): Plan<H> => {
  // The delay gates click, so single-shot actuation (fire's release write, pulse's
  // press write) routes through it. An undelayed pulse keeps its raw press edge.
  // Momentary always acts on raw press and release: the hold is the actuation, so a
  // hold delay has no meaning there.
  const span = mode === "momentary" ? TimeSpan.ZERO : new TimeSpan(delay);
  if (disabled) return { delay: span };
  if (mode === "momentary") return { down: onMouseDown, up: onMouseUp, delay: span };
  if (mode === "pulse")
    return span.isZero
      ? { down: onMouseDown, delay: span }
      : { click: onMouseDown, delay: span };
  return { click: onClick, delay: span };
};

interface ButtonProps extends Partial<
  Pick<schematic.ButtonNodeConfig, "orientation" | "size" | "mode" | "onClickDelay">
> {
  label?: schematic.ButtonNodeConfig["label"];
  fillColor?: color.Crude;
  className?: string;
  disabled?: boolean;
  onClick?: MouseEventHandler<HTMLButtonElement>;
  onMouseDown?: MouseEventHandler<HTMLButtonElement>;
  onMouseUp?: MouseEventHandler<HTMLButtonElement>;
}

export const Button = ({
  onClick,
  onMouseDown,
  onMouseUp,
  orientation = "left",
  label,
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
  // A disabled Lyra button still passes a press and a release to their handlers.
  const plan = pressPlan(mode, delay ?? 0, disabled === true, {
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
        onClick={plan.click}
        onMouseDown={primaryOnly(plan.down)}
        onMouseUp={primaryOnly(plan.up)}
        disabled={disabled}
        size={size}
        level={nodeSize.LEVELS[size]}
        direction={label?.direction}
        onClickDelay={plan.delay}
      >
        {label?.label ?? ""}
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
