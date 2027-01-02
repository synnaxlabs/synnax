// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import type { z } from "zod";

import { table } from "@/table/aether";
import { telem } from "@/telem/aether";
import { TelemTest } from "@/telem/testutil";
import { renderAether } from "@/testutil/internal";

type State = z.infer<typeof table.Reads.stateZ>;

const readOf = (channel: number, props: Partial<State["reads"][number]> = {}) => ({
  key: `r${channel}`,
  channel,
  notation: "standard" as const,
  units: "",
  ...props,
});

const setup = (
  state: State,
  values: Record<number, number> = {},
  texts: Record<number, string> = {},
) => {
  const channels = TelemTest.createChannels(values, texts);
  const h = renderAether(table.Reads, {
    state,
    telem: { factories: [channels.factory] },
  });
  return { ...h, ...channels, h };
};

describe("table/aether/Reads", () => {
  it("gives each value in its own format", () => {
    const reads = [
      readOf(1),
      readOf(1, { key: "precise", precision: 0 }),
      readOf(1, { key: "scientific", notation: "scientific" }),
      readOf(2),
      readOf(3),
    ];
    const { h } = setup({ reads }, { 1: 12.5 }, { 2: "Armed" });
    expect(h.component.texts({ all: false })).toEqual({
      r1: "12.50",
      precise: "13",
      scientific: "1.25E1",
      r2: "Armed",
      r3: "",
    });
  });

  it("gives only the texts that changed since the last call", () => {
    const { h, sources } = setup({ reads: [readOf(1), readOf(2)] }, { 1: 1, 2: 2 });
    h.component.texts({ all: true });
    expect(h.component.texts({ all: false })).toEqual({});
    sources.get(1)?.setValue(5);
    expect(h.component.texts({ all: false })).toEqual({ r1: "5.00" });
    // A change that no digit shows is not one.
    sources.get(1)?.setValue(5.001);
    expect(h.component.texts({ all: false })).toEqual({});
    expect(h.component.texts({ all: true })).toEqual({ r1: "5.00", r2: "2.00" });
  });

  it("gives the name of a value, and the number of one with no name", () => {
    const names = [{ value: 1, name: "Open" }];
    const { h, sources } = setup({ reads: [readOf(1)], names }, { 1: 1 });
    expect(h.component.texts({ all: false })).toEqual({ r1: "Open" });
    sources.get(1)?.setValue(3);
    expect(h.component.texts({ all: false })).toEqual({ r1: "3.00" });
  });

  it("gives the name of a value that a float32 cannot hold", () => {
    const names = [{ value: 4.2, name: "Half open" }];
    const { h } = setup({ reads: [readOf(1)], names }, { 1: Math.fround(4.2) });
    expect(h.component.texts({ all: false })).toEqual({ r1: "Half open" });
  });

  it("gives null while the names or a value load", () => {
    const { h, sources } = setup({ reads: [readOf(1)], names: null }, { 1: 1 });
    expect(h.component.texts({ all: false })).toEqual({ r1: null });
    h.setState((s) => ({ ...s, names: [] }));
    expect(h.component.texts({ all: false })).toEqual({ r1: "1.00" });
    const source = sources.get(1)!;
    source.status = telem.LOADING_STATUS;
    source.setValue(NaN);
    expect(h.component.texts({ all: false })).toEqual({ r1: null });
  });

  it("stops the reads that it no longer has", () => {
    const { h } = setup({ reads: [readOf(1), readOf(2)] }, { 1: 1, 2: 2 });
    h.component.texts({ all: true });
    h.setState({ reads: [readOf(2)] });
    expect(h.component.texts({ all: true })).toEqual({ r2: "2.00" });
  });
});
