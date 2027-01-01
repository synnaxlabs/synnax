// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { table } from "@/table/aether";
import { telem } from "@/telem/aether";
import { TelemTest } from "@/telem/testutil";
import { renderAether } from "@/testutil/internal";

type State = z.input<typeof table.Watch.stateZ>;

const coresZ = z.object({ count: z.number() });

const readOf = (channel: number, seconds = 30): State["reads"][number] => ({
  key: `r${channel}-${seconds}`,
  channel,
  stalenessTimeout: TimeSpan.seconds(seconds).nanoseconds,
});

const NAMED = [{ value: 0 }, { value: 1 }];

const setup = (
  state: State,
  values: Record<number, number> = {},
  texts: Record<number, string> = {},
) => {
  const channels = TelemTest.createChannels(values, texts);
  const h = renderAether(table.Watch, {
    state,
    telem: { factories: [channels.factory] },
  });
  /** Waits, then gives what the page knows. */
  const after = (ms = 1) => {
    vi.advanceTimersByTime(ms);
    const { received, stale, unmatched } = h.state;
    return { received, stale, unmatched };
  };
  return { ...channels, h, after };
};

describe("table/aether/Watch", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("tells which reads got a sample", () => {
    const { after, sources } = setup({ reads: [readOf(1), readOf(2)] });
    expect(after()).toEqual({ received: [], stale: [], unmatched: [] });
    sources.get(2)?.setValue(5);
    expect(after().received).toEqual(["r2-30"]);
  });

  it("tells a read stale after its own timeout, until a new sample", () => {
    const { after, sources } = setup({ reads: [readOf(1, 2), readOf(1, 60)] });
    sources.get(1)?.setValue(5);
    expect(after().stale).toEqual([]);
    expect(after(5000).stale).toEqual(["r1-2"]);
    sources.get(1)?.setValue(6);
    expect(after().stale).toEqual([]);
  });

  it("tells which values have no name", () => {
    const { after, sources, h } = setup({ reads: [readOf(1)], named: NAMED });
    sources.get(1)?.setValue(1);
    expect(after().unmatched).toEqual([]);
    sources.get(1)?.setValue(7);
    expect(after().unmatched).toEqual(["r1-30"]);
    h.setState((s) => ({ ...s, named: [{ value: 7 }] }));
    expect(after().unmatched).toEqual([]);
    h.setState((s) => ({ ...s, named: null }));
    sources.get(1)?.setValue(8);
    expect(after().unmatched).toEqual([]);
  });

  it("takes the float32 of a named value as that value", () => {
    const { after, sources } = setup({ reads: [readOf(1)], named: [{ value: 4.2 }] });
    sources.get(1)?.setValue(Math.fround(4.2));
    expect(after().unmatched).toEqual([]);
    sources.get(1)?.setValue(4);
    expect(after().unmatched).toEqual(["r1-30"]);
  });

  it.each([
    ["NaN", { named: NAMED, value: NaN }],
    ["a value when there are no names", { named: [], value: 1 }],
  ])("tells that %s has no name", (_, { named, value }) => {
    const { after, sources } = setup({ reads: [readOf(1)], named });
    sources.get(1)?.setValue(value);
    expect(after().unmatched).toEqual(["r1-30"]);
  });

  it("sends nothing for a sample that changes no fact", () => {
    const { after, sources, h } = setup({ reads: [readOf(1)], named: NAMED });
    sources.get(1)?.setValue(1);
    after();
    const { received } = h.state;
    sources.get(1)?.setValue(0);
    after();
    expect(h.state.received).toBe(received);
  });

  it("keeps the facts of the reads that stay", () => {
    const { after, sources, h } = setup({ reads: [readOf(1), readOf(2)] });
    [1, 2].forEach((ch) => sources.get(ch)?.setValue(5));
    expect(after().received).toEqual(["r1-30", "r2-30"]);
    h.setState((s) => ({ ...s, reads: [readOf(2), readOf(3)] }));
    expect(after().received).toEqual(["r2-30"]);
    // A read that comes back starts again.
    h.setState((s) => ({ ...s, reads: [readOf(2), readOf(1)] }));
    expect(after().received).toEqual(["r2-30"]);
  });

  it("starts again when the page connects to another Core", () => {
    const cores = [TelemTest.createChannels(), TelemTest.createChannels()];
    let current = 0;
    class Cores extends aether.Composite<typeof coresZ> {
      static readonly TYPE = "Cores";
      static readonly z = coresZ;
      override schema = coresZ;
      override afterUpdate(ctx: aether.Context): void {
        const factory = new telem.CompoundFactory([cores[current].factory]);
        telem.setContext(ctx, new telem.Context(factory));
      }
    }
    const h = renderAether(Cores, {
      state: { count: 0 },
      registry: { [table.Watch.TYPE]: table.Watch },
      children: { w: { type: table.Watch.TYPE, state: { reads: [readOf(1)] } } },
    });
    const received = () => {
      vi.advanceTimersByTime(1);
      return h.child<table.Watch>("w").state.received;
    };
    cores[0].sources.get(1)?.setValue(5);
    expect(received()).toEqual(["r1-30"]);
    current = 1;
    h.setState({ count: 1 });
    cores[0].sources.get(1)?.setValue(6);
    expect(received()).toEqual([]);
    cores[1].sources.get(1)?.setValue(7);
    expect(received()).toEqual(["r1-30"]);
  });

  it("sends nothing after it is gone", () => {
    const { after, sources, h } = setup({ reads: [readOf(1)] });
    sources.get(1)?.setValue(5);
    h.unmount();
    expect(after(60_000).received).toEqual([]);
  });
});
