// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";

import { fade } from "@/vis/fade/aether";

/**
 * @returns the CSS color that a line draws ink in. A faded one is solid, so the lines
 * under it do not show through.
 */
export const ink = (ink: color.Color | string, faded: boolean): string => {
  const css = typeof ink === "string" ? ink : color.hex(fade.ink(ink, faded));
  if (!faded) return css;
  return `color-mix(in srgb, ${css} ${fade.STRENGTH * 100}%, var(--pluto-gray-l0))`;
};

// The share of each channel in the gray of a color, as the Filter Effects spec sets it.
const LUMINANCE = [0.213, 0.715, 0.072];

/**
 * @returns the color matrix that fades a symbol over the ground, as an SVG filter takes
 * it. The symbol stays solid, so a line under it does not show through.
 */
export const matrix = (ground: color.Color): number[] => {
  const { STRENGTH, SATURATION } = fade;
  return color
    .rgba1(ground)
    .slice(0, 3)
    .flatMap((g, channel) => [
      ...LUMINANCE.map(
        (l, from) =>
          STRENGTH * (l * (1 - SATURATION) + (from === channel ? SATURATION : 0)),
      ),
      0,
      (1 - STRENGTH) * g,
    ])
    .concat(0, 0, 0, 1, 0);
};
