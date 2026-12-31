// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Box, type KindName, sized } from "@/schematic/node/agitators/drawing";
import type { Custom } from "@/schematic/node/common/custom";
import { Sketch } from "@/schematic/node/common/sketch";

const { px } = Sketch;

/** boxOf returns a box of width by height, in the units of built-in drawings, with its
 * handle at x and y, as a share of its size. */
const boxOf = (width: number, height: number, x: number, y: number): Box => ({
  dimensions: { width: px(width), height: px(height) },
  at: { x, y },
});

/** mounted returns how an agitator that stands on a vessel's nozzle draws. It draws the
 * flange it stands on, so a pipe draws no ends where it meets it. */
const mounted = (kind: KindName, box: Box) =>
  ({ ...sized(kind, box), mounted: true, ownEnds: true }) as const;

/**
 * DEFINITIONS holds each agitator and mixer by its name. An agitator that drew before
 * this family keeps the box it had, and where its handle "4" sat in that box, so its
 * shaft enters at the top of the box and its impellers fill the box where the old ones
 * did, with the drive standing above the box. A side entry agitator's box reaches into
 * its vessel from the left. The rotary mixer keeps its box centered on its line, and
 * its handles "1" and "2".
 */
export const DEFINITIONS: Record<string, Custom.Definition> = {
  agitator: {
    name: "Pitched blade turbine",
    label: "Agitator",
    ...mounted("pitched", boxOf(88, 86, 0.5, 0.01)),
  },
  propeller_agitator: {
    name: "Propeller",
    label: "Propeller agitator",
    ...mounted("propeller", boxOf(87, 87, 0.51, 0.02)),
  },
  flat_blade_agitator: {
    name: "Flat blade turbine",
    ...mounted("flat", boxOf(87, 87, 0.51, 0.02)),
  },
  paddle_agitator: {
    name: "Paddle",
    label: "Paddle agitator",
    ...mounted("paddle", boxOf(87, 87, 0.51, 0.02)),
  },
  cross_beam_agitator: {
    name: "Gate agitator",
    ...mounted("gate", boxOf(87, 87, 0.51, 0.02)),
  },
  anchor_agitator: {
    name: "Anchor",
    label: "Anchor agitator",
    ...mounted("anchor", boxOf(87, 87, 0.5, 0.02)),
  },
  helical_agitator: {
    name: "Helical ribbon",
    label: "Helical ribbon agitator",
    ...mounted("ribbon", boxOf(87, 87, 0.51, 0.02)),
  },
  sawtooth_disperser: {
    name: "Sawtooth disperser",
    label: "Disperser",
    ...mounted("sawtooth", boxOf(87, 87, 0.5, 0.02)),
  },
  two_impeller_agitator: {
    name: "Two impellers",
    label: "Agitator",
    ...mounted("two", boxOf(87, 87, 0.5, 0.02)),
  },
  side_entry_agitator: {
    name: "Side entry",
    label: "Side entry agitator",
    ...mounted("side", boxOf(87, 87, 0.02, 0.5)),
  },
  rotary_mixer: {
    name: "Inline rotor stator",
    label: "Rotor stator mixer",
    ...sized("rotorStator", boxOf(50, 33, 0.5, 0.5)),
  },
};
