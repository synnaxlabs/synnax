// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type resource, schematic } from "@synnaxlabs/client";
import {
  createTestClient,
  newVirtualChannel,
  testClientParams,
} from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, uuid } from "@synnaxlabs/x";
import { assert, describe, expect, it, vi } from "vitest";

import { color as aetherColor } from "@/color/aether";
import { control } from "@/telem/control/aether";
import { createHold } from "@/telem/control/testutil";
import { renderAether } from "@/testutil/internal";

const client = createTestClient();
const holdChannel = createHold(client);

const PALETTE = ["#dc136c", "#20a4f3", "#52ffb8"];
const OTHER = "#123456";
const DEFAULT = color.hex(theme.themeZ.parse(theme.SYNNAX_LIGHT).colors.gray.l9);

/** A subject that holds a channel of its own. */
interface Holder {
  subject: control.ColoredSubject;
  /** The color that Colors gives to the subject. */
  color: () => string;
  release: () => void;
}

/**
 * Mounts Colors, and holds channels only in the cache of its client. That client
 * connects in the background, and then each subject of another spec on the Core takes a
 * color too, so a case that depends on which color is free must not await.
 */
const setup = (palette: string[] = PALETTE) => {
  const h = renderAether(control.Colors, {
    state: {},
    synnax: { props: testClientParams() },
    series: { colors: palette.map((c) => color.construct(c)) },
    // Colors reads no telemetry, and the telem provider opens a frame feed this spec
    // does not use.
    telem: false,
  });
  const colors = h.component;
  const mounted = h.providers.synnax?.internal.client;
  const { series } = h.providers;
  assert(mounted != null && series != null);
  const { store } = mounted.control;
  const colorOf = (subject: control.ColoredSubject): string =>
    color.hex(colors.get(subject));
  let channels = 0;
  const hold = (source?: resource.ID): Holder => {
    const key = ++channels;
    const subject = { key: uuid.create(), name: "", group: 0, source };
    store.set({ key, resource: key, subject, authority: 1 });
    return {
      subject,
      color: () => colorOf(subject),
      release: () => void store.delete(key),
    };
  };
  return {
    client: mounted,
    colors,
    colorOf,
    /** Gives a new channel to a new subject. */
    hold,
    /** Holds a channel under each of `count` subjects, in order. */
    holdMany: (count: number): Holder[] => Array.from({ length: count }, () => hold()),
    /** Replaces the series colors that Colors assigns from. */
    setSeries: (next: string[]): void =>
      series._updateState({
        path: [series.key],
        type: aetherColor.SeriesProvider.TYPE,
        state: { colors: next.map((c) => color.construct(c)) },
        create: () => {
          throw new Error("should not create");
        },
      }),
  };
};

describe("control/aether/Colors", () => {
  it("should color a subject while it holds a channel of the Core", async () => {
    const { key } = await newVirtualChannel(client);
    const { client: mounted, colorOf } = setup();
    // With the cache enabled, connect() resolves only once the change stream is
    // live, so no transfer published after this point is missed.
    await mounted.connect();
    const w = await holdChannel(key);
    const colorNow = () => colorOf({ key: w.subjectKey });
    await expect.poll(colorNow).not.toEqual(DEFAULT);
    expect(PALETTE).toContain(colorNow());
    await w.close();
    await expect.poll(colorNow).toEqual(DEFAULT);
  });

  it("should give a subject holding nothing the default color", () => {
    const { colorOf } = setup();
    expect(colorOf({ key: "nobody" })).toEqual(DEFAULT);
  });

  it("should assign a different color to each subject, and keep it", () => {
    const { hold } = setup();
    const first = hold();
    const before = first.color();
    const second = hold();
    expect(first.color()).toEqual(before);
    expect(second.color()).not.toEqual(before);
    expect(PALETTE).toEqual(expect.arrayContaining([before, second.color()]));
  });

  it("should not hand a released color to a subject that still holds one", () => {
    const { hold, holdMany } = setup();
    const [released, kept] = holdMany(2);
    const before = kept.color();
    released.release();
    expect(released.color()).toEqual(DEFAULT);
    const next = hold();
    expect(kept.color()).toEqual(before);
    expect(next.color()).not.toEqual(before);
    expect(PALETTE).toContain(next.color());
  });

  it("should share colors once the palette runs out", () => {
    const colors = setup()
      .holdMany(2 * PALETTE.length)
      .map((h) => h.color());
    expect(colors).toEqual([...PALETTE, ...PALETTE]);
  });

  it("should keep each subject's place when the series colors change", () => {
    const { hold, holdMany, setSeries } = setup();
    const [released, kept] = holdMany(2);
    released.release();
    const next = hold();
    const places = (series: string[]) =>
      [kept, next].map((h) => series.indexOf(h.color()));
    const before = places(PALETTE);
    const series = ["#111111", "#222222", "#333333"];
    setSeries(series);
    expect(places(series)).toEqual(before);
    expect(before).not.toContain(-1);
  });

  it("should recolor each subject, also one whose place the new colors lack", () => {
    const { holdMany, setSeries } = setup();
    const holders = holdMany(2);
    setSeries([OTHER]);
    expect(holders.map((h) => h.color())).toEqual([OTHER, OTHER]);
  });

  it("should part subjects that shared a color when the palette grows", () => {
    const { holdMany, setSeries } = setup(PALETTE.slice(0, 1));
    const [a, b] = holdMany(2);
    expect(a.color()).toEqual(b.color());
    setSeries(PALETTE);
    expect(a.color()).not.toEqual(b.color());
  });

  it("should give a new subject a free color, not a wrapped subject's", () => {
    const { hold, holdMany } = setup();
    const holders = holdMany(PALETTE.length + 1);
    // A release can move the wrapped subject to the color it frees.
    holders.slice(0, PALETTE.length).forEach((h) => h.release());
    const next = hold();
    expect(next.color()).not.toEqual(holders[PALETTE.length].color());
  });

  it("should part subjects that share a color once a color frees up", () => {
    const holders = setup().holdMany(PALETTE.length + 1);
    const [first, second] = holders;
    const wrapped = holders[PALETTE.length];
    const shared = first.color();
    expect(wrapped.color()).toEqual(shared);
    second.release();
    expect(first.color()).toEqual(shared);
    expect(wrapped.color()).not.toEqual(first.color());
  });

  it("should part subjects that collide when the series colors shrink", () => {
    const { holdMany, setSeries } = setup();
    const [first, second, third] = holdMany(3);
    second.release();
    setSeries(PALETTE.slice(0, 2));
    expect(first.color()).not.toEqual(third.color());
  });

  it("should keep subjects apart when the same series colors arrive again", () => {
    const { hold, setSeries } = setup();
    const held = hold();
    const before = held.color();
    setSeries(PALETTE);
    expect(hold().color()).not.toEqual(before);
  });

  it("should color a subject once the series colors load", () => {
    const { hold, setSeries } = setup([]);
    const holder = hold();
    expect(holder.color()).toEqual(DEFAULT);
    setSeries(PALETTE);
    expect(PALETTE).toContain(holder.color());
  });

  it("should notify subscribers when the assignment changes", () => {
    const { colors, hold } = setup();
    const handler = vi.fn();
    colors.onChange(handler);
    hold();
    expect(handler).toHaveBeenCalled();
  });

  it("should prefer an override over the assigned color", () => {
    const { colors, hold } = setup();
    const holder = hold();
    expect(PALETTE).toContain(holder.color());
    colors.setOverrides({ [holder.subject.key]: color.construct(OTHER) });
    expect(holder.color()).toEqual(OTHER);
  });

  it("should share an override between the subjects of a source", () => {
    const { colors, hold } = setup();
    const source = schematic.resourceID(uuid.create());
    const [first, second] = [hold(source), hold(source)];
    expect(first.color()).not.toEqual(second.color());
    colors.setOverrides({ [control.colorKey(first.subject)]: color.construct(OTHER) });
    expect([first.color(), second.color()]).toEqual([OTHER, OTHER]);
  });

  it("should take crude overrides", () => {
    const { colors } = setup();
    const handler = vi.fn();
    colors.setOverrides({ valve: OTHER });
    colors.onChange(handler);
    colors.setOverrides({ valve: color.construct(OTHER) });
    expect(handler).not.toHaveBeenCalled();
  });

  it("should notify subscribers once when the overrides change", () => {
    const { colors } = setup();
    const handler = vi.fn();
    colors.onChange(handler);
    colors.setOverrides({ valve: color.construct(OTHER) });
    expect(handler).toHaveBeenCalledOnce();
    colors.setOverrides({ valve: color.construct(OTHER) });
    expect(handler).toHaveBeenCalledOnce();
  });
});
