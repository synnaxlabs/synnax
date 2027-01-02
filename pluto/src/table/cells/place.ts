// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { table } from "@synnaxlabs/client";
import type { theme } from "@synnaxlabs/lyra/theme";
import { location } from "@synnaxlabs/x";

import { readout } from "@/vis/readout/aether";

/**
 * The space between the content of a cell and its sides, as a multiple of the base
 * size. The stylesheets of the cells hold it too.
 */
export const SIDE = 1.5;

// The height of a digit, as a part of the font size.
const DIGIT_HEIGHT = 0.73;

/** Places content along one axis of a flex box. */
export const FLEX = {
  left: "start",
  top: "start",
  center: "center",
  right: "end",
  bottom: "end",
} as const;

/**
 * @returns the place of the content of a cell that has no alignment. A readout that
 * shows text or a name keeps the settings of its sparkline, but draws none.
 */
export const defaultPlace = (config: table.CellConfig, isText: boolean): location.XY =>
  config.variant === "readout" &&
  !isText &&
  config.enumeration == null &&
  config.sparkline.visible
    ? location.CENTER_LEFT
    : location.CENTER;

export interface MiddleOptions extends Pick<readout.MiddleOptions, "height"> {
  place: location.XY;
  /** The size of the font in px. */
  size: number;
  /** The height at the bottom of the cell that its content stays clear of. */
  footer?: number;
}

/**
 * @returns how far the middle of a line of text is from the top of its cell. A number
 * on the canvas has its middle there, so the cells of a row are level.
 */
export const middleOf = (
  { sizes: { base } }: Pick<theme.ThemeSpec, "sizes">,
  { place, height, size, footer = 0 }: MiddleOptions,
): number =>
  readout.middleOf({
    y: place.y,
    height,
    footer,
    fontHeight: size,
    digitHeight: size * DIGIT_HEIGHT,
    base,
  });
