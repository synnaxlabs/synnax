// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type dimensions, xy } from "@synnaxlabs/x";

import type { Keepout } from "@/schematic/keepout";
import { Label } from "@/schematic/node/common/label";
import {
  type Config,
  isAssembly,
  isContainer,
  isLaidOut,
  type LaidOut,
  PADDING,
  paddingOf,
  TOP_PADDING,
} from "@/schematic/node/groupBox/config";
import {
  type Gap,
  type Item,
  slotsOf,
  withMoving,
} from "@/schematic/node/groupBox/slots";

/** LABEL_GAP is the space between the label of a group and its parts. */
const LABEL_GAP = 6;

/** ICON_ROOM is the size of a control icon and its gap from the symbol. */
const ICON_ROOM = 24;

/** EMPTY is the size of a group that holds nothing, so a person can still see it. */
const EMPTY: dimensions.Dimensions = {
  width: 2 * PADDING,
  height: PADDING + TOP_PADDING,
};

/** labelOf returns the text that a group draws inside its frame, or empty for none. */
export const labelOf = (config: Config, name: string): string =>
  isContainer(config) || isAssembly(config) ? "" : Label.drawnText(config.label, name);

/**
 * fitsNames returns whether the frame of a group holds the names of its parts too. One
 * with no label and no look fits only their bodies.
 */
export const fitsNames = (config: Config): boolean =>
  !isContainer(config) &&
  !isAssembly(config) &&
  (!config.label.hidden ||
    config.layout != null ||
    config.fillColor != null ||
    config.strokeColor != null);

/**
 * partBox returns the box that a part draws in, which its names and its readout can
 * make higher than its body.
 * @param icon - The side that the part keeps free for its control icon, whoever has
 * control.
 */
export const partBox = (
  body: box.Box,
  extent: Pick<Keepout.Extent, "above" | "below"> | undefined,
  icon?: Keepout.IconRoom,
): box.Box => {
  const above = Math.max(extent?.above ?? 0, icon === "top" ? ICON_ROOM : 0);
  const below = Math.max(extent?.below ?? 0, icon === "bottom" ? ICON_ROOM : 0);
  return box.construct(xy.translateY(box.topLeft(body), -above), {
    width: box.width(body),
    height: box.height(body) + above + below,
  });
};

/** Frame is what a group draws around its parts, in the pixels of the diagram. */
export interface Frame {
  box: box.Box;
  /** content is the box around the parts. */
  content: box.Box;
  /** gaps are the spaces between the parts of a layout. Their boxes are in the
   * diagram. */
  gaps: Gap[];
}

export interface FrameParams {
  config: Config;
  name: string;
  /** position is the stored position of the group. */
  position: xy.XY;
  /** parts are the boxes that the parts of the group draw in. */
  parts: readonly Item[];
  /** label is the size of the label of the group, once the canvas draws it. */
  label?: dimensions.Dimensions;
  /** held are the parts that a person drags, which are not in their places. */
  held?: ReadonlySet<string>;
}

const NONE: ReadonlySet<string> = new Set();

const placed = (
  { layout }: LaidOut,
  origin: xy.XY,
  parts: readonly Item[],
  held: ReadonlySet<string>,
): Pick<Frame, "content" | "gaps"> => {
  // A held part has the place that it takes when the person lets go.
  const isHeld = (key: string): boolean => held.has(key);
  const { size, gaps } = slotsOf(
    withMoving(parts, isHeld, origin, layout).map((p) => box.dims(p.box)),
    layout,
  );
  // At rest the content is where the parts are, so a live value that outgrows its place
  // widens it only by what it covers.
  const content = parts.some((p) => held.has(p.key))
    ? box.construct(origin, size)
    : box.bound([origin, ...parts.map((p) => p.box)]);
  return {
    content,
    gaps: gaps.map((g) => ({ ...g, box: box.translate(g.box, origin) })),
  };
};

/**
 * frameOf returns the frame of a group around its parts. The label draws above the
 * parts, and its room is over the stored position, so no stored number depends on the
 * height of a text.
 */
export const frameOf = ({
  config,
  name,
  position,
  parts,
  label,
  held = NONE,
}: FrameParams): Frame => {
  const padding = paddingOf(config);
  const origin = xy.translate(position, { x: padding.left, y: padding.top });
  if (parts.length === 0) {
    const b = box.construct(position, EMPTY);
    return { box: b, content: b, gaps: [] };
  }
  let content = box.bound(parts.map((p) => p.box));
  let gaps: Gap[] = [];
  if (isLaidOut(config)) ({ content, gaps } = placed(config, origin, parts, held));
  else if (!fitsNames(config))
    content = box.construct(origin, box.bottomRight(content));
  const text = labelOf(config, name) === "" ? undefined : label;
  const room = text == null ? 0 : text.height + LABEL_GAP;
  const left = box.left(content) - padding.left;
  const top = box.top(content) - padding.top - room;
  const width = Math.max(box.width(content), text?.width ?? 0);
  return {
    content,
    gaps,
    box: box.construct(
      { x: left, y: top },
      {
        width: width + padding.left + padding.right,
        height: box.bottom(content) - top + padding.bottom,
      },
    ),
  };
};
