// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// The front faces of the C Series modules in the post, in millimeters, from NI's
// dimension drawings. x runs right from the left edge of a module, and y runs up from
// its bottom edge.

export const FACE = {
  width: 22.86,
  height: 88.11,
  radius: 2.54,
  /** The inner edges of the two side rails. */
  rails: [2.6, 20.17],
  /** The inner edges of the two latch ends. */
  caps: [3.68, 84.43],
} as const;

/** The distance between the left edges of modules in neighboring slots. */
export const SLOT_PITCH = 23.62;

export interface Rect {
  x0: number;
  x1: number;
  y0: number;
  y1: number;
}

export interface Terminal {
  label: string;
  x: number;
  y: number;
}

export interface Screw {
  x: number;
  y: number;
  radius: number;
}

const NI_9375_LABELS = [
  ...Array.from({ length: 8 }, (_, i) => `DI${i}`),
  "DI COM",
  ...Array.from({ length: 8 }, (_, i) => `DO${i}`),
  "DO COM",
  ...Array.from({ length: 8 }, (_, i) => `DI${i + 8}`),
  "NC",
  ...Array.from({ length: 8 }, (_, i) => `DO${i + 8}`),
  "Vsup",
];

const NI_9375_PITCH = 3.5;
const NI_9375_TOP = 73.82;
/** The wire entries of the left column (pins 1 to 18) and the right (19 to 36). */
const NI_9375_ENTRIES = [
  { x0: 7.81, x1: 10.61 },
  { x0: 11.01, x1: 13.81 },
];

/** The NI 9375 with its 36-pin spring terminal plug, two columns of 18. */
export const NI_9375 = {
  recess: { x0: 5.22, x1: 16.57, y0: 8.79, y1: 79.3 },
  plug: { x0: 3.11, x1: 18.31, y0: 12.37, y1: 75.77 },
  ribs: [
    { x0: 3.11, x1: 5.11 },
    { x0: 16.51, x1: 18.31 },
  ],
  /** The push buttons that open each spring, on the outer side of each column. */
  buttons: [
    { x0: 5.11, x1: 7.81 },
    { x0: 13.81, x1: 16.51 },
  ],
  entries: NI_9375_ENTRIES,
  /** The height of a wire entry and of a push button. */
  opening: 2.8,
  flanges: [
    { x: 10.51, y: 10.79, radius: 1.4 },
    { x: 10.51, y: 77.35, radius: 1.4 },
  ] satisfies Screw[],
  /** Pins 1 to 36, in order. */
  pins: NI_9375_LABELS.map((label, i): Terminal => {
    const { x0, x1 } = NI_9375_ENTRIES[Math.floor(i / 18)];
    return { label, x: (x0 + x1) / 2, y: NI_9375_TOP - NI_9375_PITCH * (i % 18) };
  }),
} as const;

const NI_9211_LABELS = [
  "TC0+",
  "TC0-",
  "TC1+",
  "TC1-",
  "TC2+",
  "TC2-",
  "TC3+",
  "TC3-",
  "NC",
  "COM",
];

const NI_9211_PITCH = 5.08;
const NI_9211_TOP = 61.46;
const NI_9211_SCREW_X = 9.38;
/** The wire entry sits left of each screw. */
const NI_9211_ENTRY_X = 6.6;

/** The NI 9211 with its 10-terminal screw plug, terminal 0 at the top. */
export const NI_9211 = {
  recess: { x0: 5.19, x1: 14.31, y0: 7.88, y1: 69.34 },
  plug: { x0: 6.88, x1: 14.11, y0: 13.2, y1: 64 },
  entry: { x: NI_9211_ENTRY_X, size: 2.4 },
  screws: NI_9211_LABELS.map((_, i): Screw => ({
    x: NI_9211_SCREW_X,
    y: NI_9211_TOP - NI_9211_PITCH * i,
    radius: 1.4,
  })),
  flanges: [
    { x: NI_9211_SCREW_X, y: 10.66, radius: 1.25 },
    { x: NI_9211_SCREW_X, y: 66.54, radius: 1.25 },
  ] satisfies Screw[],
  /** Terminals 0 to 9, at the wire entries. */
  terminals: NI_9211_LABELS.map((label, i): Terminal => ({
    label,
    x: NI_9211_ENTRY_X,
    y: NI_9211_TOP - NI_9211_PITCH * i,
  })),
} as const;

const pin = (label: string): Terminal => {
  const found = NI_9375.pins.find((p) => p.label === label);
  if (found == null) throw new Error(`NI 9375 has no pin ${label}`);
  return found;
};

const terminal = (label: string): Terminal => {
  const found = NI_9211.terminals.find((t) => t.label === label);
  if (found == null) throw new Error(`NI 9211 has no terminal ${label}`);
  return found;
};

/** The NI 9375 pins that the post wires, in the order of the post's table. */
export const OUTPUTS = {
  heater: pin("DO0"),
  green: pin("DO1"),
  yellow: pin("DO2"),
  red: pin("DO3"),
  common: pin("DO COM"),
  supply: pin("Vsup"),
};

/** The NI 9211 terminals that the post wires. */
export const THERMOCOUPLES = {
  heater: [terminal("TC0+"), terminal("TC0-")],
  room: [terminal("TC1+"), terminal("TC1-")],
} as const;
