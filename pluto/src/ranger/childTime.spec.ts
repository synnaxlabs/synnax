// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Ranger } from "@/ranger";

const OPEN = Infinity;
const DAY = new TimeStamp("2026-03-02T00:00:00Z");

/** @returns the time on the day at the 24-hour clock time, such as 13.5 for 13:30. */
const at = (hour: number): TimeStamp =>
  hour === OPEN ? TimeStamp.MAX : DAY.add(TimeSpan.minutes(Math.round(hour * 60)));

type Hours = [start: number, end: number];

const tr = ([start, end]: Hours): TimeRange => new TimeRange(at(start), at(end));

interface Case {
  name: string;
  parent: Hours;
  children: Hours[];
  want: Hours;
}

const NOT_RUNNING: Case[] = [
  {
    name: "the whole parent with no children",
    parent: [13, 15],
    children: [],
    want: [13, 15],
  },
  {
    name: "the time after the only child",
    parent: [13, 15],
    children: [[13, 14]],
    want: [14, 15],
  },
  {
    name: "the time after the last child, not a longer gap before it",
    parent: [10, 20],
    children: [
      [10, 11],
      [18, 19],
    ],
    want: [19, 20],
  },
  {
    name: "the time after the latest end, not after the latest start",
    parent: [10, 20],
    children: [
      [10, 18],
      [11, 12],
    ],
    want: [18, 20],
  },
  {
    name: "the longest gap when a child reaches the end",
    parent: [10, 20],
    children: [
      [11, 12],
      [16, 17],
      [19, 20],
    ],
    want: [12, 16],
  },
  {
    name: "the gap before the only child when it reaches the end",
    parent: [13, 15],
    children: [[14, 15]],
    want: [13, 14],
  },
  {
    name: "the longest gap between children in any order",
    parent: [10, 20],
    children: [
      [19, 20],
      [11, 12],
      [13, 16],
    ],
    want: [16, 19],
  },
  {
    name: "the longest gap around overlapping children as one block",
    parent: [10, 20],
    children: [
      [12, 15],
      [14, 17],
      [13, 14],
      [18.5, 20],
    ],
    want: [10, 12],
  },
  {
    name: "the first of two equal gaps",
    parent: [10, 20],
    children: [
      [11, 13],
      [14, 20],
    ],
    want: [10, 11],
  },
  {
    name: "the longest gap when a child runs past the end",
    parent: [13, 15],
    children: [[14, 18]],
    want: [13, 14],
  },
  {
    name: "the longest gap when a child has no end",
    parent: [13, 15],
    children: [[14, OPEN]],
    want: [13, 14],
  },
  {
    name: "the time after a child that starts before the parent",
    parent: [13, 15],
    children: [[11, 14]],
    want: [14, 15],
  },
  {
    name: "the whole parent when each child is outside it",
    parent: [13, 15],
    children: [
      [11, 13],
      [15, 16],
      [OPEN, OPEN],
    ],
    want: [13, 15],
  },
  {
    name: "the whole parent when a child fills it",
    parent: [13, 15],
    children: [[13, 15]],
    want: [13, 15],
  },
  {
    name: "a rest of one hundredth of the parent",
    parent: [10, 20],
    children: [[10, 19.9]],
    want: [19.9, 20],
  },
  {
    name: "the longest gap when the rest is under one hundredth of the parent",
    parent: [10, 20],
    children: [[12, 19.95]],
    want: [10, 12],
  },
  {
    name: "the whole parent when each gap is under one hundredth of it",
    parent: [10, 20],
    children: [
      [10.05, 15],
      [15.05, 19.95],
    ],
    want: [10, 20],
  },
  {
    name: "the time after the last child of an open parent",
    parent: [13, OPEN],
    children: [[13, 14]],
    want: [14, OPEN],
  },
  {
    name: "no start for a parent with no start",
    parent: [OPEN, OPEN],
    children: [[13, 14]],
    want: [OPEN, OPEN],
  },
];

describe("childTimeRange", () => {
  describe("planned parent", () => {
    NOT_RUNNING.forEach(({ name, parent, children, want }) =>
      it(`should suggest ${name}`, () => {
        expect(Ranger.childTimeRange(tr(parent), children.map(tr), at(1))).toEqual(
          tr(want),
        );
      }),
    );
  });

  describe("ended parent", () => {
    NOT_RUNNING.filter(({ parent: [, end] }) => end !== OPEN).forEach(
      ({ name, parent, children, want }) =>
        it(`should suggest ${name}`, () => {
          expect(Ranger.childTimeRange(tr(parent), children.map(tr), at(23))).toEqual(
            tr(want),
          );
        }),
    );
  });

  describe("running parent", () => {
    it("should start now and end with the parent", () => {
      expect(Ranger.childTimeRange(tr([13, 15]), [tr([13, 13.5])], at(14))).toEqual(
        tr([14, 15]),
      );
    });

    it("should stay open past a child that is planned for later", () => {
      expect(Ranger.childTimeRange(tr([13, OPEN]), [tr([16, 17])], at(14))).toEqual(
        tr([14, OPEN]),
      );
    });
  });

  it("should keep each nanosecond of the time of a child", () => {
    const start = DAY.add(1);
    const parent = new TimeRange(start, start.add(TimeSpan.HOUR));
    const childEnd = start.add(TimeSpan.minutes(20)).add(3);
    expect(
      Ranger.childTimeRange(parent.string, [new TimeRange(start, childEnd).string], 0),
    ).toEqual(new TimeRange(childEnd, parent.end));
  });
});
