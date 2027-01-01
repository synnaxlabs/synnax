// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type dimensions, xy } from "@synnaxlabs/x";

import { Control } from "@/schematic/control";
import type { Keepout } from "@/schematic/keepout";
import { Label } from "@/schematic/node/common/label";
import {
  type Config,
  isLaidOut,
  isPlain,
  type LaidOut,
  PADDING,
  paddingOf,
  TOP_PADDING,
} from "@/schematic/node/groupBox/config";
import {
  drawnBox,
  type Gap,
  type Item,
  slotsOf,
  withMoving,
} from "@/schematic/node/groupBox/slots";

/** LABEL_GAP is the space between the label of a group and its parts. */
const LABEL_GAP = 6;

/** EMPTY is the size of a group that holds nothing, so a person can still see it. */
const EMPTY: dimensions.Dimensions = {
  width: 2 * PADDING,
  height: PADDING + TOP_PADDING,
};

/** labelOf returns the text that a group draws inside its frame, or empty for none. */
export const labelOf = (config: Config, name: string): string =>
  isPlain(config) ? Label.drawnText(config.label, name) : "";

/** isSeen returns whether a group draws a fill, a border, or a label. One that does
 * lines up by its frame in the group around it, and one that does not by its parts. */
export const isSeen = (config: Config, name: string): boolean =>
  isPlain(config) &&
  (config.fillColor != null ||
    config.strokeColor != null ||
    labelOf(config, name) !== "");

/**
 * fitsNames returns whether the frame of a group holds the names of its parts too. One
 * with no label and no look fits only their bodies.
 */
export const fitsNames = (config: Config): boolean =>
  isPlain(config) &&
  (!config.label.hidden ||
    config.layout != null ||
    config.fillColor != null ||
    config.strokeColor != null);

const NO_REACH: Keepout.Reach = { above: 0, below: 0, left: 0, right: 0 };

/**
 * withIconRoom returns the reach of a part that also keeps a side free for its control
 * icon, whoever has control.
 */
export const withIconRoom = (
  reach: Keepout.Reach = NO_REACH,
  icon?: Keepout.IconRoom,
): Keepout.Reach => {
  const roomOn = (side: Keepout.IconRoom): number =>
    icon === side ? Control.ICON_ROOM : 0;
  return {
    left: reach.left,
    right: reach.right,
    above: Math.max(reach.above, roomOn("top")),
    below: Math.max(reach.below, roomOn("bottom")),
  };
};

/** Frame is what a group draws around its parts, in the pixels of the diagram. */
export interface Frame {
  box: box.Box;
  /** content is the box around the parts. */
  content: box.Box;
  /** body is the box around the bodies of the parts, or the frame when it has none. */
  body: box.Box;
  /** gaps are the spaces between the parts of a layout. Their boxes are in the
   * diagram. */
  gaps: Gap[];
}

export interface FrameParams {
  config: Config;
  name: string;
  /** position is the stored position of the group. */
  position: xy.XY;
  /** parts are the parts of the group as they draw. */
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
): Pick<Frame, "content" | "gaps"> & { bodies: box.Box[] } => {
  // A held part has the place that it takes when the person lets go.
  const isHeld = (key: string): boolean => held.has(key);
  const order = withMoving(parts, isHeld, origin, layout);
  const { at, size, gaps } = slotsOf(order, layout);
  const placedAt = (p: Item, i: number): box.Box =>
    box.construct(xy.translate(origin, at[i]), box.dims(p.box));
  // At rest the content is where the parts are, so a live value that outgrows its place
  // widens it only by what it covers.
  const moving = parts.some((p) => isHeld(p.key));
  return {
    content: moving
      ? box.construct(origin, size)
      : box.bound([origin, ...parts.map(drawnBox)]),
    bodies: moving ? order.map(placedAt) : parts.map((p) => p.box),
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
    return { box: b, content: b, body: b, gaps: [] };
  }
  let content = box.bound(parts.map(drawnBox));
  let bodies = parts.filter((p) => !p.tee).map((p) => p.box);
  let gaps: Gap[] = [];
  if (isLaidOut(config))
    ({ content, bodies, gaps } = placed(config, origin, parts, held));
  else if (!fitsNames(config))
    content = box.construct(origin, box.bottomRight(content));
  const text = labelOf(config, name) === "" ? undefined : label;
  const room = text == null ? 0 : text.height + LABEL_GAP;
  const left = box.left(content) - padding.left;
  const top = box.top(content) - padding.top - room;
  const width = Math.max(box.width(content), text?.width ?? 0);
  const b = box.construct(
    { x: left, y: top },
    {
      width: width + padding.left + padding.right,
      height: box.bottom(content) - top + padding.bottom,
    },
  );
  return { box: b, content, body: bodies.length > 0 ? box.bound(bodies) : b, gaps };
};
