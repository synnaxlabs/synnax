// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/Slider.css";

import { bounds } from "@synnaxlabs/x";
import { type KeyboardEvent, type ReactElement, useRef } from "react";

import { CSS } from "@/css";
import { Cursor } from "@/cursor";

export interface SliderProps {
  /** The position of the thumb, from 0 to 1. */
  value: number;
  onChange: (value: number) => void;
  label: string;
  /** The value read out to assistive technology. */
  valueText: string;
  className?: string;
  /** Can set the backgrounds `--pluto-slider-track` and `--pluto-slider-thumb`. */
  style?: CSS.VarProperties;
}

/**
 * A horizontal track with a round thumb, driven by pointer or arrow keys. An arrow key
 * moves the thumb one percent, or ten with shift.
 */
export const Slider = ({
  value,
  onChange,
  label,
  valueText,
  className,
  style,
}: SliderProps): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  Cursor.useNormalizedDrag(ref, ({ x }) => onChange(x));
  const handleKeyDown = (e: KeyboardEvent<HTMLDivElement>): void => {
    const step = Cursor.keyStep(e);
    if (step == null) return;
    e.preventDefault();
    onChange(bounds.clamp(bounds.DECIMAL, value + step));
  };
  const varStyle: CSS.VarProperties = { ...style, "--pluto-slider-value": value };
  return (
    <div
      ref={ref}
      className={CSS.cls(CSS.B("slider"), className)}
      style={varStyle}
      role="slider"
      tabIndex={0}
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(value * 100)}
      aria-valuetext={valueText}
      onKeyDown={handleKeyDown}
    >
      <div className={CSS.BE("slider", "thumb")} />
    </div>
  );
};
