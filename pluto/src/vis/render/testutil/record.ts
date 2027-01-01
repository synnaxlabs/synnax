// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type Call, Recorder } from "@/vis/render/testutil/Recorder";

/** Construct a fresh canvas {@link Recorder}. Returns an object that can be passed as
 * the `render` option to `renderAether` (or `render`), or used standalone to record
 * draw calls from non-aether code. */
export const record = (...args: ConstructorParameters<typeof Recorder>): Recorder =>
  new Recorder(...args);

/** The setTransform arguments of a canvas with no transform set. */
export const IDENTITY_TRANSFORM = [1, 0, 0, 1, 0, 0];

// The calls that place a path point or paint, so the transform applies to them.
const DRAW_OPS = new Set([
  "arc",
  "moveTo",
  "lineTo",
  "rect",
  "roundRect",
  "fill",
  "stroke",
  "fillText",
]);

/** A recorded call that draws, with the transform it drew under. */
export interface TransformedDraw extends Call {
  /** The setTransform arguments in effect for the call. */
  transform: number[];
}

/** The draws in a list of recorded calls, and the saves left open after them. */
export interface TransformReplay {
  /** Each call that places a path point or paints, in encounter order. */
  draws: TransformedDraw[];
  /** The number of saves that no restore follows. */
  depth: number;
}

/**
 * Replays each save, setTransform, and restore in calls to find the transform each
 * draw ran under. It starts at {@link IDENTITY_TRANSFORM} and ignores other transform
 * calls.
 */
export const replayTransforms = (calls: Call[]): TransformReplay => {
  const saved: number[][] = [];
  let transform = IDENTITY_TRANSFORM;
  const draws = calls.flatMap(({ op, args }) => {
    if (op === "save") saved.push(transform);
    else if (op === "restore") transform = saved.pop() ?? transform;
    else if (op === "setTransform") transform = args as number[];
    return DRAW_OPS.has(op) ? [{ op, args, transform }] : [];
  });
  return { draws, depth: saved.length };
};

/** A text drawn on a recording canvas, with the font and alignment it was drawn in. */
export interface DrawnText {
  text: string;
  x: number;
  y: number;
  font: string;
  align: CanvasTextAlign;
}

/** @returns each text drawn on the upper canvas, then each one on the overlay. */
const drawnTexts = (recorder: Recorder): DrawnText[] => {
  let font = "";
  let align: CanvasTextAlign = "start";
  const drawn: DrawnText[] = [];
  for (const { op, args } of [...recorder.upper2d.calls, ...recorder.overlay2d.calls])
    if (op === "set:font") font = String(args[0]);
    else if (op === "set:textAlign") align = args[0] as CanvasTextAlign;
    else if (op === "fillText")
      drawn.push({
        text: String(args[0]),
        x: Number(args[1]),
        y: Number(args[2]),
        font,
        align,
      });
  return drawn;
};

/** A label and the value drawn after it on the same line. */
export interface LabeledValue {
  label: DrawnText;
  value: DrawnText;
}

/**
 * @returns each right-aligned value on the upper canvas, with the left-aligned label
 * drawn last before it, as a list or card draws its rows.
 * @throws if a value has no label on its line.
 */
export const labeledValues = (recorder: Recorder): LabeledValue[] => {
  const drawn = drawnTexts(recorder);
  return drawn.flatMap((value, i) => {
    if (value.align !== "right") return [];
    const label = drawn.slice(0, i).findLast((d) => d.align === "left");
    if (label == null || Math.abs(label.y - value.y) > 1)
      throw new Error(`no label on the line of ${value.text}`);
    return [{ label, value }];
  });
};

/** @returns the font that drew text on the upper canvas, or undefined if none did. */
export const fontOf = (recorder: Recorder, text: string): string | undefined =>
  drawnTexts(recorder).find((d) => d.text === text)?.font;

/** @returns the number of glyphs that the text atlas copies onto a canvas. */
export const countGlyphs = (calls: Call[]): number =>
  calls.filter((c) => c.op === "drawImage").length;
