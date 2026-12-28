// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { dimensions } from "@synnaxlabs/x";

import { Custom } from "@/schematic/node/common/custom";
import {
  type BuiltinParams,
  part,
  type Point,
  round,
} from "@/schematic/node/common/sketch/sketch";

/** BEHAVIORS give each behavior its states, commands, and clicks. */
export const BEHAVIORS = {
  still: {},
  machine: { family: "pump" },
  switch: { family: "switch" },
  report: { family: "contact" },
  light: { family: "light" },
  reading: { states: Custom.VALUE_STATES },
} satisfies Record<string, BuiltinParams>;

/** Behavior names what a symbol shows: nothing, a machine that runs, a switch that
 * takes commands, a state it reports, a light, or a value from 0 to 100. */
export type Behavior = keyof typeof BEHAVIORS;

/** LIT_WHILE_ON lights the strokes of a part while its symbol is on. */
export const LIT_WHILE_ON = { when: Custom.whenActive(1), stroke: Custom.LIT };

/** SHOWN_WHILE_ON shows a part only while its symbol is on. */
export const SHOWN_WHILE_ON = { when: Custom.whenActive(0), hidden: true };

/** SHOWN_WHILE_OFF shows a part only while its symbol is off. */
export const SHOWN_WHILE_OFF = { when: Custom.whenActive(1), hidden: true };

/** LEVEL shows a part from its left up to the value of its symbol. */
export const LEVEL: schematic.symbol.Motion = {
  type: "level",
  state: Custom.VALUE,
  side: "left",
};

const share = (offset: number, size: number): number =>
  round((offset / size) * 1e4) / 1e4;

/** move carries a part of a drawing of size from one offset at the bottom of the value
 * to another at its top. */
export const move = (
  from: Point,
  to: Point,
  { width, height }: dimensions.Dimensions,
): schematic.symbol.Motion => ({
  type: "move",
  state: Custom.VALUE,
  from: { x: share(from[0], width), y: share(from[1], height) },
  to: { x: share(to[0], width), y: share(to[1], height) },
});

type RoleLook = Omit<schematic.symbol.Look, "key" | "part"> &
  Partial<Pick<schematic.symbol.Look, "key">>;

/** Role is a part that a drawing can hold: the class of its shapes, its key, its name,
 * and its looks. A look takes the key of its part unless it sets its own. */
export type Role = readonly [
  className: string,
  key: string,
  name: string,
  ...looks: RoleLook[],
];

/** looksOf returns the parts and looks of the roles whose classes are in markup. */
export const looksOf = (
  markup: string,
  roles: readonly Role[],
): Pick<schematic.symbol.Spec, "parts" | "looks"> => {
  const drawn = roles.filter(([className]) => markup.includes(className));
  return {
    parts: drawn.map(([className, key, name]) => part(key, name, className)),
    looks: drawn.flatMap(([, key, , ...looks]) =>
      looks.map((look) => ({ key, ...look, part: key })),
    ),
  };
};
