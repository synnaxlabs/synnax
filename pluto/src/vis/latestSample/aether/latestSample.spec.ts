// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { latestSample } from "@/vis/latestSample/aether";

const START = TimeStamp.seconds(1000);

// Null stands for a source that has reported no sample time.
const setup = (initial: TimeStamp | null = START, interval?: TimeSpan) => {
  const source = telemTest.source<number>(1);
  source.end = initial ?? undefined;
  const h = renderAether(latestSample.LatestSample, {
    state: { source: telemTest.numberSourceSpec(source), interval },
  });
  const arrive = (at: TimeStamp | null): void => {
    source.end = at ?? undefined;
    source.setValue(source.value().data + 1);
  };
  return { h, source, arrive };
};

describe("latestSample/aether/LatestSample", () => {
  it("should report the source's newest sample time on mount", () => {
    const { h } = setup();
    expect(h.state.sample?.time).toEqual(START);
  });

  it("should report null until the source has a sample time", () => {
    const { h, arrive } = setup(null);
    expect(h.state.sample).toBeNull();
    arrive(START);
    expect(h.state.sample?.time).toEqual(START);
  });

  // A remote source opens its stream on the first value read, so the leaf must read.
  it("should read the source's value on mount", () => {
    const source = telemTest.source<number>(1);
    const value = vi.spyOn(source, "value");
    renderAether(latestSample.LatestSample, {
      state: { source: telemTest.numberSourceSpec(source) },
    });
    expect(value).toHaveBeenCalled();
  });

  it("should follow a sample one second newer", () => {
    const { h, arrive } = setup();
    arrive(START.add(TimeSpan.SECOND));
    expect(h.state.sample?.time).toEqual(START.add(TimeSpan.SECOND));
  });

  it("should skip a sample less than one second newer", () => {
    const { h, arrive } = setup();
    arrive(START.add(TimeSpan.milliseconds(999)));
    expect(h.state.sample?.time).toEqual(START);
  });

  it("should skip a sample older than the last report", () => {
    const { h, arrive } = setup();
    arrive(START.sub(TimeSpan.seconds(5)));
    expect(h.state.sample?.time).toEqual(START);
  });

  it("should keep the last report when the source loses its sample time", () => {
    const { h, arrive } = setup();
    arrive(null);
    expect(h.state.sample?.time).toEqual(START);
  });

  it("should push at most once per second of sample time", () => {
    const { h, arrive } = setup();
    const setState = vi.spyOn(h.component, "setState");
    for (let i = 1; i <= 20; i++) arrive(START.add(TimeSpan.milliseconds(100 * i)));
    expect(setState).toHaveBeenCalledTimes(2);
    expect(h.state.sample?.time).toEqual(START.add(TimeSpan.seconds(2)));
  });

  it("should report the value of the newest sample", () => {
    const { h, arrive } = setup();
    expect(h.state.sample?.value).toEqual(1);
    arrive(START.add(TimeSpan.SECOND));
    expect(h.state.sample?.value).toEqual(2);
  });

  it("should report NaN, which a sensor that is not connected can write", () => {
    const { h, source } = setup(null);
    source.end = START;
    source.setValue(NaN);
    expect(h.state.sample).toEqual({ time: START, value: NaN });
  });

  it("should report more often with a shorter interval", () => {
    const { h, arrive } = setup(START, TimeSpan.milliseconds(100));
    arrive(START.add(TimeSpan.milliseconds(100)));
    expect(h.state.sample?.time).toEqual(START.add(TimeSpan.milliseconds(100)));
  });

  describe("paired source", () => {
    const setupPair = (end: TimeStamp | null) => {
      const source = telemTest.source<number>(1);
      source.end = START;
      const paired = telemTest.source<number>(10);
      paired.end = end ?? undefined;
      const h = renderAether(latestSample.LatestSample, {
        state: {
          source: telemTest.numberSourceSpec(source),
          paired: telemTest.numberSourceSpec(paired),
        },
      });
      return { h, source, paired };
    };

    it("should report the two values of one time together", () => {
      const { h, source, paired } = setupPair(START);
      expect(h.state.sample).toEqual({ time: START, value: 1, paired: 10 });
      source.setShown({ unit: "psi" });
      paired.setShown({ unit: "V" });
      const setState = vi.spyOn(h.component, "setState");
      const next = START.add(TimeSpan.SECOND);
      // One frame changes both sources before the first of them notifies.
      [source.end, paired.end] = [next, next];
      paired.setValue(20);
      source.setValue(source.value().data);
      expect(h.state.sample).toEqual({
        time: next,
        value: 1,
        unit: "psi",
        paired: 20,
        pairedUnit: "V",
      });
      expect(setState).toHaveBeenCalledOnce();
    });

    it("should report the value alone while the times differ", () => {
      const { h, source } = setupPair(START);
      const next = START.add(TimeSpan.SECOND);
      source.end = next;
      source.setValue(2);
      expect(h.state.sample).toEqual({ time: next, value: 2 });
    });

    it("should add a paired value that arrives after the report", () => {
      const { h, paired } = setupPair(null);
      expect(h.state.sample).toEqual({ time: START, value: 1 });
      paired.end = START;
      paired.setValue(20);
      expect(h.state.sample).toEqual({ time: START, value: 1, paired: 20 });
    });

    it("should stop listening and clean up the paired source on delete", () => {
      const { h, paired } = setupPair(null);
      const cleanup = vi.spyOn(paired, "cleanup");
      h.unmount();
      expect(cleanup).toHaveBeenCalledOnce();
      paired.end = START;
      paired.setValue(20);
      expect(h.state.sample).toEqual({ time: START, value: 1 });
    });
  });

  it("should stop listening and clean up the source on delete", () => {
    const { h, source, arrive } = setup();
    const cleanup = vi.spyOn(source, "cleanup");
    h.unmount();
    expect(cleanup).toHaveBeenCalledTimes(1);
    arrive(START.add(TimeSpan.minutes(1)));
    expect(h.state.sample?.time).toEqual(START);
  });
});
