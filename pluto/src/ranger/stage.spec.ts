// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { ranger } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { type CrudeTimeRange, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { renderHook, waitFor } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { Ranger } from "@/ranger";
import { createAsyncSynnaxWrapper } from "@/testutil";

// A float64 holds the nanoseconds of this instant exactly.
const EXACT = new Date(Date.UTC(2026, 0, 1));

describe("getStage", () => {
  it("returns 'to_do' if now is before start", () => {
    const now = TimeStamp.now();
    const tr = { start: now.add(TimeSpan.HOUR), end: now.add(TimeSpan.HOUR.mult(2)) };
    expect(Ranger.getStage(tr)).toBe("to_do");
  });

  it("returns 'completed' if now is after end", () => {
    const now = TimeStamp.now();
    const tr = { start: now.sub(TimeSpan.HOUR.mult(2)), end: now.sub(TimeSpan.HOUR) };
    expect(Ranger.getStage(tr)).toBe("completed");
  });

  it("returns 'in_progress' if now is between start and end", () => {
    const now = TimeStamp.now();
    const tr = { start: now.sub(TimeSpan.HOUR), end: now.add(TimeSpan.HOUR) };
    expect(Ranger.getStage(tr)).toBe("in_progress");
  });

  it("returns 'in_progress' if now is at start", () => {
    const now = TimeStamp.now();
    expect(Ranger.getStage({ start: now, end: now.add(TimeSpan.HOUR) }, now)).toBe(
      "in_progress",
    );
  });

  it("returns 'completed' if now is at end", () => {
    const now = TimeStamp.now();
    expect(Ranger.getStage({ start: now.sub(TimeSpan.HOUR), end: now }, now)).toBe(
      "completed",
    );
  });
});

describe("moveToStage", () => {
  let original: TimeRange;
  let now: TimeStamp;
  beforeEach(() => {
    now = TimeStamp.now();
  });
  describe("when now is before start", () => {
    beforeEach(() => {
      original = new TimeRange(now.add(TimeSpan.HOUR), now.add(TimeSpan.HOUR.mult(2)));
    });
    it("changes nothing when changing to 'to_do'", () => {
      expect(Ranger.moveToStage(original, "to_do")).toEqual(original);
    });
    it("only moves start time to now when changing to 'in_progress'", () => {
      const modified = Ranger.moveToStage(original, "in_progress");
      expect(modified.end).toEqual(original.end);
      expect(modified.start.span(TimeStamp.now()).seconds).toBeLessThan(1);
    });
    it("moves both start and end time to now when changing to 'completed'", () => {
      const modified = Ranger.moveToStage(original, "completed");
      expect(modified.start.span(TimeStamp.now()).seconds).toBeLessThan(1);
      expect(modified.end.span(TimeStamp.now()).seconds).toBeLessThan(1);
    });
  });
  describe("when now is between start and end", () => {
    beforeEach(() => {
      original = new TimeRange(now.sub(TimeSpan.HOUR), now.add(TimeSpan.HOUR));
    });
    it("moves start time to end time when changing stage to 'to_do'", () => {
      const modified = Ranger.moveToStage(original, "to_do");
      expect(modified.start).toEqual(original.end);
      expect(modified.end).toEqual(original.end);
    });
    it("changes nothing when changing stage to 'in_progress'", () => {
      expect(Ranger.moveToStage(original, "in_progress")).toEqual(original);
    });
    it("moves end time to now when changing to 'completed'", () => {
      const modified = Ranger.moveToStage(original, "completed");
      expect(modified.start).toEqual(original.start);
      expect(modified.end.span(TimeStamp.now()).seconds).toBeLessThan(1);
    });
  });
  describe("when now is after end", () => {
    beforeEach(() => {
      original = new TimeRange(now.sub(TimeSpan.HOUR.mult(2)), now.sub(TimeSpan.HOUR));
    });
    it("moves both start and end times to TimeStamp.MAX when changing to 'to_do'", () => {
      const modified = Ranger.moveToStage(original, "to_do");
      expect(modified.start).toEqual(TimeStamp.MAX);
      expect(modified.end).toEqual(TimeStamp.MAX);
    });
    it("moves end time to TimeStamp.MAX when changing to 'in_progress'", () => {
      const modified = Ranger.moveToStage(original, "in_progress");
      expect(modified.start).toEqual(original.start);
      expect(modified.end).toEqual(TimeStamp.MAX);
    });
    it("changes nothing when changing to 'completed'", () => {
      expect(Ranger.moveToStage(original, "completed")).toEqual(original);
    });
  });
  describe("when now is at a bound", () => {
    // A bound 1 ns from now keeps every nanosecond, so these read the exact instant.
    beforeEach(() => {
      now = new TimeStamp(1_781_000_000_000_000_001n);
    });
    it("moves a start at now to the end when changing to 'to_do'", () => {
      original = new TimeRange(now, now.add(TimeSpan.HOUR));
      const modified = Ranger.moveToStage(original, "to_do", now);
      expect(Ranger.getStage(modified, now)).toBe("to_do");
    });
    it("clears an end at now when changing to 'in_progress'", () => {
      original = new TimeRange(now.sub(TimeSpan.HOUR), now);
      const modified = Ranger.moveToStage(original, "in_progress", now);
      expect(modified.end).toEqual(TimeStamp.MAX);
    });
    it("stamps the end at exactly now when changing to 'completed'", () => {
      original = new TimeRange(now.sub(TimeSpan.HOUR), TimeStamp.MAX);
      const modified = Ranger.moveToStage(original, "completed", now);
      expect(modified.end).toEqual(now);
      expect(Ranger.getStage(modified, now)).toBe("completed");
    });
    it("stamps the start at exactly now when changing to 'in_progress'", () => {
      original = new TimeRange(now.add(TimeSpan.HOUR), TimeStamp.MAX);
      const modified = Ranger.moveToStage(original, "in_progress", now);
      expect(modified.start).toEqual(now);
      expect(Ranger.getStage(modified, now)).toBe("in_progress");
    });
  });
});

describe("moveToStage with exact bounds", () => {
  it("should keep every nanosecond of the start when a range stops", () => {
    const start = TimeStamp.now().sub(TimeSpan.HOUR).add(TimeSpan.nanoseconds(1));
    const stopped = Ranger.moveToStage(
      new TimeRange(start, TimeStamp.MAX),
      "completed",
    );
    expect(stopped.start.valueOf()).toBe(start.valueOf());
  });
});

describe("crude inputs", () => {
  const range = { start: 100n, end: 200n };

  it("should read the stage of a range of bigints at a number", () => {
    expect(Ranger.getStage(range, 150)).toBe("in_progress");
  });

  it("should move a range of bigints to a stage at a bigint", () => {
    expect(Ranger.moveToStage(range, "completed", 150n)).toEqual(
      new TimeRange(100n, 150n),
    );
  });

  it("should start a range of bigints as of a number", () => {
    expect(Ranger.moveToStage(range, "in_progress", 50)).toEqual(
      new TimeRange(50n, 200n),
    );
  });

  it("should read the stage of a range of bigints at a TimeStamp", () => {
    expect(Ranger.getStage(range, new TimeStamp(200n))).toBe("completed");
  });

  it("should describe the changes between two ranges of numbers", () => {
    const start = Number(TimeStamp.now().add(TimeSpan.HOUR).valueOf());
    const changes = Ranger.describeChanges(
      { start, end: start + 1000 },
      { start, end: start + 2000 },
      "start",
    );
    expect(changes).toEqual([
      {
        kind: "moved",
        bound: "end",
        before: new TimeStamp(start + 1000),
        after: new TimeStamp(start + 2000),
      },
    ]);
  });
});

describe("describeChanges", () => {
  it("should report an end that moves by one nanosecond", () => {
    const start = TimeStamp.now().add(TimeSpan.HOUR);
    const end = start.add(TimeSpan.HOUR);
    const range = new TimeRange(start, end);
    const next = new TimeRange(start, end.add(TimeSpan.nanoseconds(1)));
    expect(Ranger.describeChanges(range, next, "start")).toEqual([
      { kind: "moved", bound: "end", before: end, after: next.end },
    ]);
  });

  it("should report nothing for the bounds a commit leaves alone", () => {
    const start = TimeStamp.now().add(TimeSpan.HOUR);
    const range = new TimeRange(start, start.add(TimeSpan.HOUR));
    expect(Ranger.describeChanges(range, range, "start")).toEqual([]);
  });
});

describe("moveToStage with exact bounds", () => {
  it("should keep every nanosecond of the start when a range stops", () => {
    const start = TimeStamp.now().sub(TimeSpan.HOUR).add(TimeSpan.nanoseconds(1));
    const stopped = Ranger.moveToStage(
      new TimeRange(start, TimeStamp.MAX),
      "completed",
    );
    expect(stopped.start.valueOf()).toBe(start.valueOf());
  });
});

describe("crude inputs", () => {
  const range = { start: 100n, end: 200n };

  it("should read the stage of a range of bigints at a number", () => {
    expect(Ranger.getStage(range, 150)).toBe("in_progress");
  });

  it("should move a range of bigints to a stage at a bigint", () => {
    expect(Ranger.moveToStage(range, "completed", 150n)).toEqual(
      new TimeRange(100n, 150n),
    );
  });

  it("should start a range of bigints as of a number", () => {
    expect(Ranger.moveToStage(range, "in_progress", 50)).toEqual(
      new TimeRange(50n, 200n),
    );
  });

  it("should read the stage of a range of bigints at a TimeStamp", () => {
    expect(Ranger.getStage(range, new TimeStamp(200n))).toBe("completed");
  });

  it("should describe the changes between two ranges of numbers", () => {
    const start = Number(TimeStamp.now().add(TimeSpan.HOUR).valueOf());
    const changes = Ranger.describeChanges(
      { start, end: start + 1000 },
      { start, end: start + 2000 },
      "start",
    );
    expect(changes).toEqual([
      {
        kind: "moved",
        bound: "end",
        before: new TimeStamp(start + 1000),
        after: new TimeStamp(start + 2000),
      },
    ]);
  });
});

describe("useClock", () => {
  beforeEach(() => {
    vi.useFakeTimers({ now: EXACT });
  });
  afterEach(() => {
    vi.useRealTimers();
  });
  it("should catch up when a new range starts between its time and now", () => {
    const start = TimeStamp.now();
    const unset = TimeStamp.MAX.nanoseconds;
    const { result, rerender } = renderHook(
      ({ range }: { range: CrudeTimeRange }) => Ranger.useClock(range),
      { initialProps: { range: { start: unset, end: unset } } },
    );
    vi.setSystemTime(start.add(TimeSpan.HOUR).date());
    const range = { start: start.add(TimeSpan.minutes(30)).nanoseconds, end: unset };
    rerender({ range });
    expect(Ranger.getStage(range, result.current)).toBe("in_progress");
  });
});

const AT = TimeStamp.seconds(1000);
const DAY = TimeSpan.days(1);

const rangeOf = (start: TimeStamp, end: TimeStamp): ranger.Range =>
  ({ timeRange: new TimeRange(start, end) }) as ranger.Range;

describe("nextCrossing", () => {
  it("should return null for a filter that reads no time", () => {
    const ranges = [rangeOf(AT.add(TimeSpan.SECOND), TimeStamp.MAX)];
    expect(Ranger.nextCrossing({ labeled: true }, ranges, AT)).toBeNull();
    expect(Ranger.nextCrossing(undefined, ranges, AT)).toBeNull();
  });

  it("should cross when a range in a time filter leaves at its end plus the span", () => {
    const end = AT.sub(TimeSpan.HOUR);
    const ranges = [rangeOf(AT.sub(TimeSpan.days(2)), end)];
    expect(Ranger.nextCrossing({ recent: DAY }, ranges, AT)).toEqual(end.add(DAY));
  });

  it("should cross at the first start or end after the instant for a stage filter", () => {
    const start = AT.add(TimeSpan.seconds(5));
    const end = AT.add(TimeSpan.seconds(3));
    const ranges = [rangeOf(start, TimeStamp.MAX), rangeOf(AT.sub(DAY), end)];
    expect(Ranger.nextCrossing({ stages: ["in_progress"] }, ranges, AT)).toEqual(end);
  });

  it("should not cross at an open end", () => {
    const ranges = [rangeOf(AT.sub(DAY), TimeStamp.MAX)];
    expect(Ranger.nextCrossing({ stages: ["in_progress"] }, ranges, AT)).toBeNull();
  });
});

describe("useNextRanges", () => {
  const client = createTestClient();
  let wrapper: FC<PropsWithChildren>;
  let at: TimeStamp;
  let created: ranger.Key[];
  const createAt = async (offset: TimeSpan): Promise<ranger.Range> => {
    const start = at.add(offset);
    const range = await client.ranges.create({
      name: "next",
      timeRange: new TimeRange(start, start.add(TimeSpan.HOUR)),
    });
    created.push(range.key);
    return range;
  };
  const renderNext = () =>
    renderHook(() => Ranger.useNextRanges({ stages: ["to_do"] }, at), { wrapper });
  // The next range to start comes first. A running range of another spec may follow.
  const startingOf = (ranges: ranger.Range[]): ranger.Key | undefined => ranges[0]?.key;

  beforeEach(async () => {
    wrapper = await createAsyncSynnaxWrapper({ client });
    // Far past the ranges of other specs, so none of them starts between these.
    at = TimeStamp.now().add(TimeSpan.days(365 * 150));
    created = [];
  });
  afterEach(async () => {
    await client.ranges.delete(created);
  });

  it("should load the next range to start after the current one is deleted", async () => {
    const first = await createAt(TimeSpan.minutes(1));
    const second = await createAt(TimeSpan.minutes(2));
    const { result } = renderNext();
    await waitFor(() => expect(startingOf(result.current)).toBe(first.key));
    await client.ranges.delete(first.key);
    await waitFor(() => expect(startingOf(result.current)).toBe(second.key));
  });

  it("should show a created range that starts before the current one", async () => {
    const later = await createAt(TimeSpan.minutes(2));
    const { result } = renderNext();
    await waitFor(() => expect(startingOf(result.current)).toBe(later.key));
    const sooner = await createAt(TimeSpan.minutes(1));
    await waitFor(() => expect(startingOf(result.current)).toBe(sooner.key));
  });

  it("should load the next range to start after the current one moves past it", async () => {
    const moved = await createAt(TimeSpan.minutes(1));
    const second = await createAt(TimeSpan.minutes(2));
    const { result } = renderNext();
    await waitFor(() => expect(startingOf(result.current)).toBe(moved.key));
    const start = at.add(TimeSpan.minutes(3));
    const value = { start: start.valueOf(), end: start.add(TimeSpan.HOUR).valueOf() };
    await client.ranges.dispatch(moved.key, ranger.set({ path: ["timeRange"], value }));
    await waitFor(() => expect(startingOf(result.current)).toBe(second.key));
  });
});
