// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { metrics } from "@synnaxlabs/client";
import { Size, TimeSpan } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { diskNoteOf, sharesOf } from "@/feature/cluster/load";

const createLoad = (free: number, filling?: number): metrics.Load => ({
  cpu: 12,
  memory: 50,
  disk: {
    size: Size.gigabytes(100),
    free: Size.gigabytes(free),
    reserve: Size.gigabytes(10),
  },
  filling: filling == null ? undefined : Size.gigabytes(filling),
  recording: Size.megabytes(2),
});

describe("sharesOf", () => {
  it("should show how full the disk itself is", () => {
    expect(sharesOf(createLoad(40)).disk?.now).toBeCloseTo(0.6);
  });

  it("should add no more than the Core can still save", () => {
    expect(sharesOf(createLoad(40, 20)).disk?.next).toBeCloseTo(0.2);
    expect(sharesOf(createLoad(40, 500)).disk?.next).toBeCloseTo(0.3);
  });

  it("should have no disk for a Core that keeps its samples in memory", () => {
    expect(sharesOf({ ...createLoad(40), disk: undefined }).disk).toBeUndefined();
  });
});

describe("diskNoteOf", () => {
  it.each([
    ["nothing while it lasts more than a weekend", TimeSpan.hours(80), null],
    [
      "a warning within a weekend",
      TimeSpan.hours(48),
      ["Disk full in 48 h", "warning"],
    ],
    ["a warning from 9 h on", TimeSpan.hours(8.6), ["Disk full in 9 h", "warning"]],
    [
      "an error for 8 h, from above",
      TimeSpan.hours(8.4),
      ["Disk full in 8 h", "error"],
    ],
    [
      "an error for 8 h, from below",
      TimeSpan.hours(7.6),
      ["Disk full in 8 h", "error"],
    ],
    [
      "minutes for a short time",
      TimeSpan.minutes(60),
      ["Disk full in 60 min", "error"],
    ],
    [
      "no zero while there is room",
      TimeSpan.seconds(5),
      ["Disk full in 1 min", "error"],
    ],
    ["that it is full", TimeSpan.ZERO, ["Disk full", "error"]],
    ["nothing while the Core has no forecast", undefined, null],
  ] as const)("should say %s", (_, diskFullIn, expected) => {
    // The disk fills fast by what it will take, and the Core has the last word.
    const note = diskNoteOf({ ...createLoad(40, 500), diskFullIn });
    expect(note && [note.text, note.variant]).toEqual(expected);
  });
});
