// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/command/Light.css";

import { color } from "@synnaxlabs/x";
import type { CSSProperties, ReactElement, ReactNode } from "react";

import { CSS } from "@/css";

const COLOR = CSS.variable("symbol-color");
const WIDTH = CSS.variable("command-light-width");

// The parts of the light, from its long faint end to its short bright head.
const PARTS = ["end", "middle", "head"] as const;

/** The class of an element whose lines turn gray while its light goes round it. */
export const WAITING_CLASS = CSS.M("waiting");

// How wide the light of a path is, in pixels.
const PATH_WIDTH = 2.5;

const partsOf = (part: (className: string) => ReactNode): ReactNode =>
  PARTS.map((name) => part(CSS.cls(CSS.BE("command-light", "part"), CSS.M(name))));

export interface BoxLightProps {
  /** The color of the control. The light is the primary color without one. */
  color?: color.Crude;
  /** Whether the control is filled with its color, so the light contrasts with it. */
  solid?: boolean;
  className?: string;
}

/**
 * BoxLight is a light that goes round the edge of a control while the device can still
 * respond to it. It fills the nearest positioned element and takes no press.
 */
export const BoxLight = ({
  color: colorVal,
  solid = false,
  className,
}: BoxLightProps): ReactElement => {
  const tint = color.rgbaString(colorVal);
  const style: CSSProperties = { [COLOR]: tint };
  return (
    <svg
      aria-hidden
      style={style}
      className={CSS.cls(
        CSS.B("command-light"),
        CSS.BM("command-light", "box"),
        CSS.symbolColored,
        solid && CSS.M("solid"),
        className,
      )}
    >
      {partsOf((className) => (
        <rect key={className} className={className} pathLength={100} />
      ))}
    </svg>
  );
};

export interface PathLightProps {
  /** The outline that the light follows. */
  path: string;
  /** How many pixels one unit of the path is. */
  scale: number;
  /** The color of the symbol. The light is the color of a plain symbol without one. */
  color?: color.Crude;
}

/**
 * PathLight is the light of a {@link BoxLight} that follows an outline inside a
 * drawing.
 */
export const PathLight = ({
  path,
  scale,
  color: colorVal,
}: PathLightProps): ReactElement => {
  // A stroke that does not scale with the drawing has dashes of the wrong length in
  // Chromium, so the width undoes the scale.
  const style: CSSProperties = {
    [COLOR]: color.rgbaString(colorVal),
    [WIDTH]: `${PATH_WIDTH / scale}px`,
  };
  return (
    <g
      aria-hidden
      style={style}
      className={CSS.cls(CSS.B("command-light"), CSS.symbolColored)}
    >
      {partsOf((className) => (
        <path key={className} className={className} d={path} pathLength={100} />
      ))}
    </g>
  );
};
