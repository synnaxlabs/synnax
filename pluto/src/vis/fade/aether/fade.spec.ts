// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { fade } from "@/vis/fade/aether";

describe("fade", () => {
  describe("ink", () => {
    const RED = color.construct("#ff0000");
    it("should keep the color of a part that is not faded", () => {
      expect(fade.ink(RED, false)).toEqual(RED);
    });
    it("should lower the saturation of a faded part", () => {
      expect(fade.ink(RED, true)).toEqual(color.saturate(RED, fade.SATURATION));
    });
  });

  describe("Fade", () => {
    beforeEach(() => {
      vi.useFakeTimers();
    });
    afterEach(() => {
      vi.useRealTimers();
    });

    it("should start at its opacity with no ease", () => {
      const f = new fade.Fade();
      f.update(true);
      expect(f.opacity).toBe(fade.STRENGTH);
      expect(f.easing).toBe(false);
    });

    it("should ease to each new opacity and then rest", () => {
      const f = new fade.Fade();
      f.update(false);
      f.update(true);
      f.step();
      expect(f.opacity).toBe(1);
      expect(f.easing).toBe(true);
      vi.advanceTimersByTime(80);
      f.step();
      expect(f.opacity).toBeLessThan(1);
      expect(f.opacity).toBeGreaterThan(fade.STRENGTH);
      vi.advanceTimersByTime(80);
      f.step();
      expect(f.opacity).toBe(fade.STRENGTH);
      expect(f.easing).toBe(false);
    });

    it("should turn around from the opacity it has", () => {
      const f = new fade.Fade();
      f.update(false);
      f.update(true);
      vi.advanceTimersByTime(80);
      f.step();
      const before = f.opacity;
      f.update(false);
      expect(f.opacity).toBeCloseTo(before);
      vi.advanceTimersByTime(160);
      f.step();
      expect(f.opacity).toBe(1);
    });

    it("should ask for one more frame when its last one drew before the end", () => {
      const f = new fade.Fade();
      f.update(false);
      f.update(true);
      vi.advanceTimersByTime(100);
      f.step();
      // The frame takes longer to draw than the rest of the ease.
      vi.advanceTimersByTime(200);
      expect(f.easing).toBe(true);
      f.step();
      expect(f.opacity).toBe(fade.STRENGTH);
      expect(f.easing).toBe(false);
    });

    it("should go on with its ease when the target stays", () => {
      const f = new fade.Fade();
      f.update(false);
      f.update(true);
      vi.advanceTimersByTime(80);
      f.step();
      f.update(true);
      vi.advanceTimersByTime(80);
      f.step();
      expect(f.easing).toBe(false);
    });
  });
});
