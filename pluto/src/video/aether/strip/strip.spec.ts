// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { box, color, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { strip } from "@/video/aether/strip";
import { canvasTest } from "@/vis/render/testutil";

const WIDTH = 600;
const REGION = box.construct({ x: 50, y: 400 }, { width: WIDTH, height: 30 });
const THEME = theme.themeZ.parse(theme.SYNNAX_DARK);
const { MINUTE, SECOND } = TimeSpan;
// Noon, so that no spec crosses midnight.
const NOW = new TimeStamp([2026, 3, 4], "UTC").add(TimeSpan.hours(12));

describe("video/aether/strip", () => {
  let s: strip.Strip;
  let recorder: ReturnType<typeof canvasTest.record>;
  beforeEach(() => {
    s = new strip.Strip({ onChange: vi.fn(), handleError: vi.fn() });
    recorder = canvasTest.record();
  });

  // The seconds before now of the time at x.
  const age = (x: number, now = NOW): number =>
    s.timeAt(x, WIDTH, now).span(now).seconds;

  const draw = (playback: Partial<strip.Playback> = {}, now = NOW): strip.Drawn => {
    recorder.upper2d.calls.length = 0;
    return s.draw({
      canvas: recorder.upper2d,
      texts: recorder.text,
      theme: THEME,
      region: REGION,
      playback: { recorded: [], position: null, playing: false, ...playback },
      now,
    });
  };

  // The left and the width of each rectangle that a draw fills with the color, in
  // pixels from the left of the strip.
  const filled = (fill: color.Crude): number[][] => {
    let style = "";
    return recorder.upper2d.calls.flatMap(({ op, args }) => {
      if (op === "set:fillStyle") style = String(args[0]);
      if (op !== "fillRect" || style !== color.hex(fill)) return [];
      const [x, , width] = args as number[];
      return [[Math.round(x - 50), Math.round(width)]];
    });
  };
  const recordings = () => filled(THEME.colors.gray.l8).sort(([a], [b]) => a - b);
  const head = () => filled(THEME.colors.primary.z)[0][0];
  const texts = () =>
    recorder.upper2d.calls.flatMap(({ op, args }) =>
      op === "fillText" ? [String(args[0])] : [],
    );

  describe("window", () => {
    it("should show the last six minutes", () => {
      expect([age(0), age(WIDTH / 2), age(WIDTH)]).toEqual([360, 180, 0]);
    });

    it("should follow now until a zoom or a pan leaves it", () => {
      const later = NOW.add(MINUTE);
      expect(age(WIDTH, later)).toBe(0);
      s.pan(-WIDTH, WIDTH, NOW);
      expect(age(WIDTH, NOW)).toBe(360);
      expect(age(WIDTH, later)).toBe(420);
    });

    it("should follow now again once a pan comes back to it", () => {
      s.pan(-WIDTH, WIDTH, NOW);
      s.pan(WIDTH * 5, WIDTH, NOW);
      expect(age(WIDTH, NOW.add(MINUTE))).toBe(0);
    });

    it("should keep the time under the pointer in place in a zoom", () => {
      s.zoom(150, WIDTH, 0.5, NOW);
      expect(age(150)).toBeCloseTo(270);
      expect(age(0) - age(WIDTH)).toBeCloseTo(180);
    });

    it("should show no less than five seconds and no more than twelve hours", () => {
      s.zoom(WIDTH, WIDTH, 1e-9, NOW);
      expect(age(0)).toBeCloseTo(5);
      s.zoom(WIDTH, WIDTH, 1e9, NOW);
      expect(age(0)).toBeCloseTo(12 * 3600);
    });

    it("should give a time inside the window for a drag past its ends", () => {
      expect([age(-40), age(WIDTH + 40)]).toEqual([360, 0]);
    });

    it("should turn its page when a play leaves it", () => {
      s.pan(-WIDTH, WIDTH, NOW);
      const inside = NOW.sub(TimeSpan.minutes(7));
      s.follow(inside, NOW);
      expect(age(WIDTH)).toBe(360);
      const past = NOW.sub(TimeSpan.minutes(5));
      s.follow(past, NOW);
      expect(age(0)).toBeGreaterThan(300);
      expect(age(WIDTH)).toBeLessThan(60);
    });
  });

  describe("show", () => {
    const ago = (seconds: number): TimeStamp => NOW.sub(TimeSpan.seconds(seconds));

    it("should span the time range, with room at both ends", () => {
      s.show(new TimeRange(ago(2000), ago(1000)), NOW);
      expect(age(0)).toBeCloseTo(2030);
      expect(age(WIDTH)).toBeCloseTo(970);
      expect(age(0, NOW.add(MINUTE))).toBeCloseTo(2090);
    });

    it.each([
      ["days", 100],
      ["weeks", 1000],
    ])("should show the start of a time range of %s", (_, hours) => {
      s.show(new TimeRange(ago(hours * 3600), ago(3600)), NOW);
      const room = age(0) / 3600 - hours;
      expect(room).toBeGreaterThan(0);
      expect(room).toBeLessThan(0.5);
      expect(age(0) - age(WIDTH)).toBeCloseTo(12 * 3600);
    });

    it("should follow now for a time range that goes on", () => {
      s.show(new TimeRange(ago(600), TimeStamp.MAX), NOW);
      expect(age(WIDTH, NOW.add(MINUTE))).toBe(0);
      expect(age(0)).toBeGreaterThan(600);
      expect(age(0)).toBeLessThan(650);
    });

    it("should follow now for a time range that starts later", () => {
      s.show(new TimeRange(NOW.add(MINUTE), NOW.add(MINUTE.mult(2))), NOW);
      expect(age(WIDTH)).toBe(0);
    });

    it("should follow now again at its first span", () => {
      const first = age(0);
      s.show(new TimeRange(ago(8), ago(1)), NOW);
      s.followNow();
      expect([age(0), age(WIDTH)]).toEqual([first, 0]);
    });

    it("should keep the span of a zoom when it follows now again", () => {
      s.zoom(WIDTH, WIDTH, 2, NOW);
      const zoomed = age(0);
      s.pan(-WIDTH, WIDTH, NOW);
      s.followNow();
      expect([age(0), age(WIDTH)]).toEqual([zoomed, 0]);
    });
  });

  describe("isLive", () => {
    it("should hold only near the end of a window that follows now", () => {
      expect([s.isLive(WIDTH - 2, WIDTH), s.isLive(WIDTH - 50, WIDTH)]).toEqual([
        true,
        false,
      ]);
      s.pan(-WIDTH, WIDTH, NOW);
      expect(s.isLive(WIDTH - 2, WIDTH)).toBe(false);
    });
  });

  describe("draw", () => {
    const minutesAgo = (start: number, end: number): TimeRange =>
      new TimeRange(NOW.sub(TimeSpan.minutes(start)), NOW.sub(TimeSpan.minutes(end)));

    it("should show each recording at its time, with the break between them", () => {
      draw({ recorded: [minutesAgo(5, 4), minutesAgo(3, 1)] });
      expect(recordings()).toEqual([
        [100, 100],
        [300, 200],
      ]);
    });

    it("should cut a recording at the ends of the window", () => {
      draw({ recorded: [minutesAgo(60, 5)] });
      expect(recordings()).toEqual([[0, 100]]);
      draw({ recorded: [minutesAgo(60, 50)] });
      expect(recordings()).toEqual([]);
    });

    it("should not look through the recordings before its window", () => {
      const look = vi.fn();
      const old = Array.from({ length: 100 }, (_, i) => {
        const tr = minutesAgo(300 - i, 299.5 - i);
        const { end } = tr;
        Object.defineProperty(tr, "end", { get: () => (look(), end) });
        return tr;
      });
      draw({ recorded: [...old, minutesAgo(5, 4), minutesAgo(3, 1)] });
      expect(recordings()).toHaveLength(2);
      expect(look).toHaveBeenCalledOnce();
    });

    it("should leave out the recordings after its window", () => {
      s.pan(-WIDTH, WIDTH, NOW);
      draw({ recorded: [minutesAgo(11, 10), minutesAgo(3, 1)] });
      expect(recordings()).toEqual([[100, 100]]);
    });

    it("should show a recording that goes on up to now", () => {
      const start = NOW.sub(MINUTE);
      draw({ recorded: [new TimeRange(start, NOW.sub(SECOND))] });
      expect(recordings()).toEqual([[500, 100]]);
      draw({ recorded: [new TimeRange(start, NOW.sub(TimeSpan.seconds(6)))] });
      expect(recordings()).toEqual([[500, 90]]);
    });

    it("should show a recording too short for a pixel", () => {
      const start = NOW.sub(MINUTE);
      draw({ recorded: [new TimeRange(start, start.add(TimeSpan.milliseconds(10)))] });
      expect(recordings()).toEqual([[500, 1]]);
    });

    it("should put the head at the position, or at now while live", () => {
      draw({ position: NOW.sub(TimeSpan.minutes(3)) });
      expect(head()).toBe(299);
      draw();
      expect(head()).toBe(598);
    });

    it("should name the time under the pointer, and Live at the end", () => {
      draw();
      expect(texts()).not.toContain("Live");
      s.hovered = 300;
      draw();
      const time = NOW.sub(TimeSpan.minutes(3)).toString("preciseTime", "local");
      expect(texts()).toContain(time);
      s.hovered = WIDTH - 1;
      draw();
      expect(texts()).toContain("Live");
    });

    it("should ask for a draw once now moves by a pixel, and none once pinned", () => {
      expect(draw().delay).toBeCloseTo(360_000 / WIDTH);
      s.zoom(WIDTH, WIDTH, 100, NOW);
      expect(draw().delay).toBe(1000);
      s.pan(-WIDTH, WIDTH, NOW);
      expect(draw().delay).toBeUndefined();
    });
  });

  describe("ranges", () => {
    const client = createTestClient();

    it("should show the ranges of its window, and grow by their lanes", async () => {
      // The strip draws every range in its window, so this one is in a year of its own.
      const now = new TimeStamp([1970, 1, 1], "UTC")
        .add(TimeSpan.days(Math.floor(Math.random() * 1000)))
        .add(TimeSpan.seconds(Math.floor(Math.random() * 80_000)));
      const empty = draw({}, now).height;
      const fixed = { type: "fixed" as const, value: "#7C3AED" };
      const minutes = (start: number, end: number): TimeRange =>
        new TimeRange(now.sub(TimeSpan.minutes(start)), now.sub(TimeSpan.minutes(end)));
      const created = await client.ranges.create([
        { name: "Hot fire", timeRange: minutes(5, 1), color: fixed },
        { name: "Burst", timeRange: minutes(3, 2), color: fixed },
        { name: "Next week", timeRange: minutes(-10_080, -10_090), color: fixed },
      ]);
      onTestFinished(async () => {
        s.close();
        await client.ranges.delete(created.map((r) => r.key));
      });
      s.update(client, now);
      await vi.waitFor(() => {
        draw({}, now);
        expect(texts()).toEqual(expect.arrayContaining(["Hot fire", "Burst"]));
      });
      expect(texts()).not.toContain("Next week");
      expect(draw({}, now).height).toBeGreaterThan(empty);
    });
  });

  describe("bounds", () => {
    it("should hold the label over the strip", () => {
      s.hovered = 300;
      draw();
      const top = box.top(strip.Strip.bounds(REGION));
      const ys = recorder.upper2d.calls.flatMap(({ op, args }) =>
        op === "roundRect" ? [args[1] as number] : [],
      );
      expect(ys.length).toBeGreaterThan(0);
      expect(Math.min(...ys)).toBeGreaterThanOrEqual(top);
    });
  });

  describe("clockOf", () => {
    const now = new TimeStamp([2026, 3, 4], "UTC").add(TimeSpan.hours(20));

    it.each([2, 365])("should give the date of a time %s days ago", (days) => {
      const other = now.sub(TimeSpan.days(days));
      expect(strip.clockOf(now, now, false)).toBe(now.toString("time", "local"));
      expect(strip.clockOf(now, now, true)).toBe(now.toString("preciseTime", "local"));
      expect(strip.clockOf(other, now, false)).toBe(
        other.toString("dateTime", "local"),
      );
      expect(strip.clockOf(other, now, true)).toBe(
        other.toString("preciseDate", "local"),
      );
    });
  });
});
