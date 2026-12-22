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

/**
 * @returns the CSS filter that fades a symbol over the ground. The symbol stays solid,
 * so a line under it does not show through.
 */
export const filter = (ground: color.Color): string => {
  // A filter only maps toward black, white, or middle gray. Contrast turns about middle
  // gray and brightness scales from black, so together they land on a dark ground. A
  // light ground goes through an inverted copy.
  const [r, g, b] = color.rgba1(ground);
  const level = (r + g + b) / 3;
  const light = level > 0.5;
  const dark = light ? 1 - level : level;
  const contrast = 1 - 2 * dark * (1 - fade.STRENGTH);
  const steps = [`brightness(${fade.STRENGTH / contrast})`, `contrast(${contrast})`];
  if (light) steps.unshift("invert(1)");
  if (light) steps.push("invert(1)");
  return [`saturate(${fade.SATURATION})`, ...steps].join(" ");
};
