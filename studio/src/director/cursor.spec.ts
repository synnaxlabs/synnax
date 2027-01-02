// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { CLICK_SHRINK_SCALE, minimumJerk, synthesize } from "@/director";
import type { Event, Timeline } from "@/timeline";

const FPS = 60;

const timeline = (events: Event[], frames = 10 * FPS): Timeline => ({
  meta: {
    version: 1,
    fps: FPS,
    width: 1920,
    height: 1080,
    dsf: 2,
    theme: "light",
    frames,
  },
  origin: { x: 100, y: 100 },
  events,
});

describe("minimumJerk", () => {
  it("should start at 0, end at 1, and pass the midpoint at half time", () => {
    expect(minimumJerk(0)).toEqual(0);
    expect(minimumJerk(1)).toEqual(1);
    expect(minimumJerk(0.5)).toBeCloseTo(0.5, 5);
  });

  it("should have zero velocity at the endpoints", () => {
    const eps = 1e-4;
    expect(minimumJerk(eps) / eps).toBeLessThan(0.01);
    expect((1 - minimumJerk(1 - eps)) / eps).toBeLessThan(0.01);
  });
});

describe("synthesize", () => {
  describe("travel", () => {
    const track = synthesize(
      timeline([{ type: "move", tick: 120, x: 500, y: 300, duration: 60 }]),
    );

    it("should hold the origin before travel begins", () => {
      expect(track[30]).toMatchObject({ x: 100, y: 100 });
    });

    it("should settle on the waypoint after arrival", () => {
      expect(track[400].x).toBeCloseTo(500, 1);
      expect(track[400].y).toBeCloseTo(300, 1);
    });

    it("should be mid-travel between departure and arrival", () => {
      expect(track[90].x).toBeGreaterThan(100);
      expect(track[90].x).toBeLessThan(500);
    });
  });

  const events: Event[] = [
    { type: "move", tick: 120, x: 800, y: 600, duration: 40 },
    { type: "pointerdown", tick: 150, x: 800, y: 600, button: "left" },
    { type: "pointerup", tick: 160, x: 800, y: 600, button: "left" },
  ];

  it("should settle on the click position by click time", () => {
    const track = synthesize(timeline(events));
    const atClick = track[150];
    expect(Math.abs(atClick.x - 800)).toBeLessThan(15);
    expect(Math.abs(atClick.y - 600)).toBeLessThan(15);
  });

  it("should shrink the cursor while pressed and recover after release", () => {
    const track = synthesize(timeline(events));
    expect(track[158].scale).toBeLessThan(1);
    expect(track[158].scale).toBeGreaterThanOrEqual(CLICK_SHRINK_SCALE);
    expect(track[159].pressed).toBe(true);
    expect(track.at(-1)!.scale).toEqual(1);
    expect(track.at(-1)!.pressed).toBe(false);
  });

  it("should produce one sample per frame with finite velocity", () => {
    const tl = timeline(events);
    const track = synthesize(tl);
    expect(track).toHaveLength(tl.meta.frames);
    for (const s of track) {
      expect(Number.isFinite(s.vx)).toBe(true);
      expect(Number.isFinite(s.vy)).toBe(true);
    }
  });

  it("should be deterministic", () => {
    expect(synthesize(timeline(events))).toEqual(synthesize(timeline(events)));
  });

  it("should fade the cursor out after it sits idle", () => {
    const track = synthesize(timeline(events, 20 * FPS));
    expect(track[200].opacity).toEqual(1);
    expect(track.at(-1)!.opacity).toEqual(0);
  });

  it("should keep the cursor visible while it travels", () => {
    const track = synthesize(timeline(events));
    // The cursor sits idle before this travel, so its first frames fade it back in.
    for (let f = 90; f <= 160; f++) expect(track[f].opacity).toEqual(1);
  });

  it("should fade back in when the cursor moves again", () => {
    const wake: Event[] = [
      ...events,
      { type: "move", tick: 900, x: 200, y: 200, duration: 40 },
    ];
    const track = synthesize(timeline(wake, 20 * FPS));
    expect(track[820].opacity).toEqual(0);
    expect(track[920].opacity).toEqual(1);
  });

  it("should stay pressed and track the waypoint through a drag", () => {
    const events: Event[] = [
      { type: "move", tick: 60, x: 300, y: 300, duration: 30 },
      { type: "pointerdown", tick: 60, x: 300, y: 300, button: "left" },
      { type: "move", tick: 180, x: 1200, y: 700, duration: 100 },
      { type: "pointerup", tick: 200, x: 1200, y: 700, button: "left" },
    ];
    const track = synthesize(timeline(events));
    for (let f = 70; f <= 195; f++) expect(track[f].pressed).toBe(true);
    expect(track[130].x).toBeGreaterThan(track[90].x);
    expect(track[240].x).toBeCloseTo(1200, 0);
    expect(track[240].y).toBeCloseTo(700, 0);
    expect(track[240].pressed).toBe(false);
  });

  it("should hold the cursor near the path while a drag is pressed", () => {
    const events: Event[] = [
      { type: "move", tick: 60, x: 300, y: 300, duration: 30 },
      { type: "pointerdown", tick: 60, x: 300, y: 300, button: "left" },
      { type: "move", tick: 180, x: 1200, y: 700, duration: 100 },
      { type: "pointerup", tick: 200, x: 1200, y: 700, button: "left" },
    ];
    const track = synthesize(timeline(events));
    for (let f = 80; f <= 180; f++) {
      const x = 300 + 900 * minimumJerk((f - 80) / 100);
      expect(Math.abs(track[f].x - x)).toBeLessThan(12);
    }
  });
});
