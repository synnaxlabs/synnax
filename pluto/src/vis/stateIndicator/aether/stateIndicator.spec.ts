// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const OPTIONS = [
  { key: "closed", value: 0 },
  { key: "open", value: 1 },
];

interface SetupOptions {
  sourceValue?: number;
  options?: typeof OPTIONS;
  stalenessTimeout?: number;
}

const setup = ({
  sourceValue = 0,
  options = OPTIONS,
  stalenessTimeout,
}: SetupOptions = {}) => {
  const source = telemTest.source<number>(sourceValue);
  const h = renderAether(stateIndicator.StateIndicator, {
    state: stateIndicator.stateZ.parse({
      options,
      source: telemTest.numberSourceSpec(source),
      ...(stalenessTimeout != null ? { stalenessTimeout } : {}),
    }),
  });
  return { h, source };
};

describe("stateIndicator/aether/StateIndicator", () => {
  describe("matched option", () => {
    it("should match the option the source value maps to", () => {
      const { h } = setup({ sourceValue: 1 });
      expect(h.state.key).toBe("open");
    });

    it("should report a null key for an unmapped value", () => {
      const { h, source } = setup({ sourceValue: 1 });
      source.setValue(7);
      expect(h.state.key).toBeNull();
    });

    it.each([4.2, 0.333333333])(
      "should match the option %d of a float32 channel",
      (value) => {
        const options = [...OPTIONS, { key: "vent", value }];
        const { h } = setup({ sourceValue: Math.fround(value), options });
        expect(h.state).toMatchObject({ key: "vent", unmatched: false });
      },
    );

    it("should match an option by the shortest text of its float32", () => {
      const options = [{ key: "vent", value: 14.6959488 }];
      const { h } = setup({ sourceValue: 14.695949, options });
      expect(h.state).toMatchObject({ key: "vent", unmatched: false });
    });

    it("should prefer the option that is exactly the source value", () => {
      const sourceValue = Math.fround(4.2);
      const options = [
        { key: "near", value: 4.2 },
        { key: "exact", value: sourceValue },
      ];
      expect(setup({ sourceValue, options }).h.state.key).toBe("exact");
    });

    it("should not match an integer to its neighbor", () => {
      const options = [{ key: "fault", value: 2 ** 24 + 1 }];
      const { h } = setup({ sourceValue: 2 ** 24, options });
      expect(h.state).toMatchObject({ key: null, unmatched: true });
    });

    // A source reads NaN when its channel is cleared or deleted.
    it("should report a null key when the source goes empty", () => {
      const { h, source } = setup({ sourceValue: 1 });
      source.setValue(NaN);
      expect(h.state.key).toBeNull();
    });
  });

  it("should match no option while its unit does not convert", () => {
    const { h, source } = setup({ sourceValue: 1 });
    source.setShown({ unit: "°C", mismatched: true });
    expect(h.state).toMatchObject({ key: null, unmatched: false });
  });

  describe("unmatched", () => {
    it("should be set only while a value matches no option", () => {
      const { h, source } = setup({ sourceValue: 7 });
      expect(h.state.unmatched).toBe(true);
      source.setValue(1);
      expect(h.state.unmatched).toBe(false);
      source.setValue(2);
      expect(h.state.unmatched).toBe(true);
    });

    it.each([
      ["the source has no data", { sourceValue: NaN }],
      ["there are no options to match", { sourceValue: 7, options: [] }],
    ])("should not be set when %s", (_, options) => {
      expect(setup(options).h.state.unmatched).toBe(false);
    });

    it("should clear when a new option matches the value", () => {
      const { h } = setup({ sourceValue: 7 });
      h.setState((p) => ({ ...p, options: [...OPTIONS, { key: "vent", value: 7 }] }));
      expect(h.state).toMatchObject({ key: "vent", unmatched: false });
    });
  });

  describe("staleness", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    it("should start out live", () => {
      const { h } = setup({ stalenessTimeout: TimeSpan.seconds(1).nanoseconds });
      expect(h.state.stale).toBe(false);
    });

    it("should stay live before the source has ever sent", () => {
      const { h } = setup({ stalenessTimeout: TimeSpan.seconds(1).nanoseconds });
      vi.advanceTimersByTime(10000);
      expect(h.state.stale).toBe(false);
    });

    it("should turn stale when the source stops sending", () => {
      const { h, source } = setup({
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      source.setValue(1);
      vi.advanceTimersByTime(1250);
      expect(h.state.stale).toBe(true);
    });

    it("should stay live while the source keeps sending", () => {
      const { h, source } = setup({
        stalenessTimeout: TimeSpan.seconds(5).nanoseconds,
      });
      for (let i = 0; i < 10; i++) {
        vi.advanceTimersByTime(1000);
        source.setValue(i % 2);
      }
      expect(h.state.stale).toBe(false);
    });

    // A channel parked on one state still delivers samples, so it must not read stale.
    it("should stay live while the source repeats the same value", () => {
      const { h, source } = setup({
        sourceValue: 1,
        stalenessTimeout: TimeSpan.seconds(5).nanoseconds,
      });
      for (let i = 0; i < 10; i++) {
        vi.advanceTimersByTime(1000);
        source.setValue(1);
      }
      expect(h.state.stale).toBe(false);
    });

    it("should turn live again when the source sends after going stale", () => {
      const { h, source } = setup({
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      source.setValue(1);
      vi.advanceTimersByTime(1250);
      expect(h.state.stale).toBe(true);
      source.setValue(0);
      expect(h.state.stale).toBe(false);
    });

    // The fill encodes the state, so a stale indicator must keep the matched option.
    it("should keep the matched option while stale", () => {
      const { h, source } = setup({
        stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      });
      source.setValue(1);
      vi.advanceTimersByTime(1250);
      expect(h.state.stale).toBe(true);
      expect(h.state.key).toBe("open");
    });

    it("should release its registration on delete", () => {
      const { h } = setup({ stalenessTimeout: TimeSpan.seconds(1).nanoseconds });
      h.unmount();
      expect(vi.getTimerCount()).toEqual(0);
    });
  });
});
