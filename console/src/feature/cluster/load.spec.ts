// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { metrics } from "@synnaxlabs/client";
import { Size } from "@synnaxlabs/x";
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
    ["nothing while it lasts more than a weekend", 40, 9, null],
    ["a warning within a weekend", 40, 15, ["Disk full in 48 h", "warning"]],
    // 30 GB of room, filled in 8.4 hours and in 7.6 hours.
    ["an error for 8 hours, rounded down", 40, 85.7, ["Disk full in 8 h", "error"]],
    ["an error for 8 hours, rounded up", 40, 94.7, ["Disk full in 8 h", "error"]],
    ["a warning from 9 hours on", 40, 80, ["Disk full in 9 h", "warning"]],
    ["an error within a shift", 40, 120, ["Disk full in 6 h", "error"]],
    ["minutes when little is left", 11, 24, ["Disk full in 60 min", "error"]],
    [
      "that it is full, also when nothing is known yet",
      10,
      undefined,
      ["Disk full", "error"],
    ],
    ["nothing while it does not fill", 11, 0, null],
    ["nothing before the Core knows it", 11, undefined, null],
  ] as const)("should say %s", (_, free, filling, expected) => {
    const note = diskNoteOf(createLoad(free, filling));
    expect(note && [note.text, note.variant]).toEqual(expected);
  });
});
