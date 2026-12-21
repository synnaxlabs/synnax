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
import { color, TimeSpan } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type MouseEventHandler,
  type ReactElement,
  useEffect,
  useRef,
} from "react";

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

// The release of a press can land outside the button, and a native drag or a window
// that loses focus swallows the mouseup, so each of them releases the hold.
const useWindowRelease = (onRelease?: () => void): (() => void) | undefined => {
  const stop = useRef<(() => void) | null>(null);
  useEffect(() => () => stop.current?.(), []);
  if (onRelease == null) return undefined;
  return () => {
    stop.current?.();
    const release = (): void => {
      stop.current?.();
      onRelease();
    };
    const handleUp = (e: MouseEvent): void => {
      if (e.button === LEFT_BUTTON) release();
    };
    window.addEventListener("mouseup", handleUp, true);
    document.addEventListener("dragstart", release, true);
    window.addEventListener("blur", release);
    stop.current = () => {
      window.removeEventListener("mouseup", handleUp, true);
      document.removeEventListener("dragstart", release, true);
      window.removeEventListener("blur", release);
      stop.current = null;
    };
  };
};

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
  // The activation delay gates Base.Button's onClick, so single-shot actuation
  // (fire's release write, pulse's press write) routes through it. An undelayed
  // pulse keeps its raw press edge. Momentary always acts on raw press/release:
  // the hold is the actuation, so a hold delay has no meaning there.
  const delayed = (delay ?? 0) > 0;
  const holdRelease = useWindowRelease(onMouseUp);
  let handlers: Pick<ButtonProps, "onClick" | "onMouseDown">;
  // A disabled Lyra button still passes a press and a release to their handlers.
  if (disabled) handlers = {};
  else if (mode === "momentary")
    handlers = {
      onMouseDown: primaryOnly((e) => {
        onMouseDown?.(e);
        holdRelease?.();
      }),
    };
  else if (mode === "pulse")
    handlers = delayed
      ? { onClick: onMouseDown }
      : { onMouseDown: primaryOnly(onMouseDown) };
  else handlers = { onClick };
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
        {...handlers}
        disabled={disabled}
        size={size}
        level={nodeSize.LEVELS[size]}
        direction={label?.direction}
        onClickDelay={mode === "momentary" ? 0 : new TimeSpan(delay ?? 0)}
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
