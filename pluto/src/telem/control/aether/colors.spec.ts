// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  type framer,
  type resource,
  schematic,
} from "@synnaxlabs/client";
import { createTestClient, testClientParams } from "@synnaxlabs/client/testutil";
import { theme } from "@synnaxlabs/lyra/theme";
import { color, DataType, id, TimeStamp, uuid } from "@synnaxlabs/x";
import { afterEach, assert, describe, expect, it, vi } from "vitest";

import { color as aetherColor } from "@/color/aether";
import { control } from "@/telem/control/aether";
import { renderAether } from "@/testutil/internal";

const client = createTestClient();

const THEME = theme.themeZ.parse(theme.SYNNAX_LIGHT);
const PALETTE = ["#dc136c", "#20a4f3", "#52ffb8"].map((c) => color.construct(c));
const DEFAULT_COLOR = THEME.colors.gray.l9;
const POLL = { timeout: 5000 };
// Each test creates channels, connects a client, and takes control, so the default
// per-test budget is too small.
const SUITE = { timeout: 30_000 };

const openWriters: framer.Writer[] = [];

afterEach(async () => {
  await Promise.all(openWriters.splice(0).map(async (w) => await w.close()));
});

const createChannels = async (count: number): Promise<channel.Channel[]> =>
  await client.channels.create(
    Array.from({ length: count }, () => ({
      name: `control_${id.create()}`,
      dataType: DataType.FLOAT64,
      virtual: true,
    })),
  );

interface Holder {
  subject: control.ColoredSubject;
  release: () => Promise<void>;
}

/** Takes control of the channel under a fresh subject. Any writer left open at the end
 * of the test is closed. */
const hold = async (ch: channel.Channel, source?: resource.ID): Promise<Holder> => {
  const w = await client.openWriter({
    start: TimeStamp.now(),
    channels: [ch.key],
    controlSubject: { source },
  });
  openWriters.push(w);
  return {
    subject: { key: w.subjectKey, source },
    release: async () => {
      openWriters.splice(openWriters.indexOf(w), 1);
      await w.close();
    },
  };
};

interface Setup {
  colors: control.Colors;
  /** Replaces the series colors that Colors assigns from. */
  setSeries: (colors: color.Color[]) => void;
  /** Whether the client knows that the subject holds a channel. */
  holds: (subject: control.ColoredSubject) => boolean;
}

/** Mounts Colors against the test cluster and waits for its change stream. */
const setup = async (
  channels: channel.Channel[],
  palette: color.Color[] = PALETTE,
): Promise<Setup> => {
  const h = renderAether(control.Colors, {
    state: {},
    synnax: { props: testClientParams() },
    series: { colors: palette },
    // Colors reads no telemetry, and the telem provider opens a frame feed this spec
    // does not use.
    telem: false,
  });
  const provider = h.providers.synnax;
  assert(provider != null);
  const { client: mounted } = provider.internal;
  assert(mounted != null);
  // With the cache enabled, connect() resolves only once the change stream is
  // live, so no transfer published after this point is missed.
  await mounted.connect();
  if (channels.length > 0)
    await mounted.control.retrieve(channels.map(({ key }) => key));
  const { series: seriesProvider } = h.providers;
  assert(seriesProvider != null);
  const setSeries = (colors: color.Color[]): void =>
    seriesProvider._updateState({
      path: [seriesProvider.key],
      type: aetherColor.SeriesProvider.TYPE,
      state: { colors },
      create: () => {
        throw new Error("should not create");
      },
    });
  const holds = (subject: control.ColoredSubject): boolean =>
    mounted.control.store.get().some((s) => s.subject.key === subject.key);
  return { colors: h.component, setSeries, holds };
};

/** Waits until the subject holds a color, and returns it. */
const assigned = async (
  colors: control.Colors,
  subject: control.ColoredSubject,
): Promise<color.Color> => {
  await expect
    .poll(() => color.equals(colors.get(subject), DEFAULT_COLOR), POLL)
    .toBe(false);
  return colors.get(subject);
};

describe("control/aether/Colors", SUITE, () => {
  it("should assign a palette color to a subject holding control", async () => {
    const [ch] = await createChannels(1);
    const { colors } = await setup([ch]);
    const { subject } = await hold(ch);
    const assignedColor = await assigned(colors, subject);
    expect(PALETTE.some((c) => color.equals(c, assignedColor))).toBe(true);
  });

  it("should assign a different color to each subject", async () => {
    const channels = await createChannels(2);
    const { colors } = await setup(channels);
    const [first, second] = await Promise.all(channels.map((ch) => hold(ch)));
    const firstColor = await assigned(colors, first.subject);
    const secondColor = await assigned(colors, second.subject);
    expect(color.equals(firstColor, secondColor)).toBe(false);
  });

  it("should keep a subject's color when an unrelated subject appears", async () => {
    const [first, second] = await createChannels(2);
    const { colors } = await setup([first, second]);
    const { subject } = await hold(first);
    const before = await assigned(colors, subject);
    const other = await hold(second);
    await assigned(colors, other.subject);
    expect(color.equals(colors.get(subject), before)).toBe(true);
  });

  it("should give a subject holding nothing the default color", async () => {
    const { colors } = await setup([]);
    expect(color.equals(colors.get({ key: "nobody" }), DEFAULT_COLOR)).toBe(true);
  });

  it("should return a released subject to the default color", async () => {
    const [ch] = await createChannels(1);
    const { colors } = await setup([ch]);
    const { subject, release } = await hold(ch);
    await assigned(colors, subject);
    await release();
    await expect
      .poll(() => color.equals(colors.get(subject), DEFAULT_COLOR), POLL)
      .toBe(true);
  });

  it("should not hand a released color to a subject that still holds one", async () => {
    const [first, second, third] = await createChannels(3);
    const { colors } = await setup([first, second, third]);
    const released = await hold(first);
    const kept = await hold(second);
    await assigned(colors, released.subject);
    const keptColor = await assigned(colors, kept.subject);
    await released.release();
    const next = await hold(third);
    const nextColor = await assigned(colors, next.subject);
    expect(color.equals(nextColor, keptColor)).toBe(false);
  });

  it("should share colors once the palette runs out", async () => {
    const channels = await createChannels(PALETTE.length + 1);
    const { colors } = await setup(channels);
    const holders = await Promise.all(channels.map((ch) => hold(ch)));
    // One poll over the whole fan-in: the transfers arrive in any order, so a
    // per-subject window would starve whichever lands last.
    await expect
      .poll(
        () =>
          holders.every(
            ({ subject }) => !color.equals(colors.get(subject), DEFAULT_COLOR),
          ),
        { timeout: 20_000 },
      )
      .toBe(true);
    const distinct = new Set(
      holders.map(({ subject }) => color.hex(colors.get(subject))),
    );
    expect(distinct.size).toBeLessThan(holders.length);
  });

  it("should recolor each subject when the series colors change", async () => {
    const [ch] = await createChannels(1);
    const { colors, setSeries } = await setup([ch]);
    const { subject } = await hold(ch);
    await assigned(colors, subject);
    const next = color.construct("#123456");
    setSeries([next]);
    expect(color.equals(colors.get(subject), next)).toBe(true);
  });

  it("should keep each subject's place when the series colors change", async () => {
    const [first, second, third] = await createChannels(3);
    const { colors, setSeries } = await setup([first, second, third]);
    const released = await hold(first);
    await assigned(colors, released.subject);
    const kept = await hold(second);
    await assigned(colors, kept.subject);
    await released.release();
    await expect
      .poll(() => color.equals(colors.get(released.subject), DEFAULT_COLOR), POLL)
      .toBe(true);
    const next = await hold(third);
    await assigned(colors, next.subject);
    const place = ({ subject }: Holder, series: color.Color[]): number =>
      series.findIndex((c) => color.equals(c, colors.get(subject)));
    const places = [place(kept, PALETTE), place(next, PALETTE)];
    const series = ["#111111", "#222222", "#333333"].map((c) => color.construct(c));
    setSeries(series);
    expect([place(kept, series), place(next, series)]).toEqual(places);
  });

  it("should reassign a subject whose place the new series colors lack", async () => {
    const [first, second] = await createChannels(2);
    const { colors, setSeries } = await setup([first, second]);
    const kept = await hold(first);
    await assigned(colors, kept.subject);
    const moved = await hold(second);
    await assigned(colors, moved.subject);
    const next = color.construct("#123456");
    setSeries([next]);
    expect(color.equals(colors.get(kept.subject), next)).toBe(true);
    expect(color.equals(colors.get(moved.subject), next)).toBe(true);
  });

  it("should part subjects that shared a color when the palette grows", async () => {
    const [first, second] = await createChannels(2);
    const { colors, setSeries } = await setup([first, second], PALETTE.slice(0, 1));
    const [a, b] = await Promise.all([hold(first), hold(second)]);
    await assigned(colors, a.subject);
    await assigned(colors, b.subject);
    setSeries(PALETTE);
    expect(color.equals(colors.get(a.subject), colors.get(b.subject))).toBe(false);
  });

  it("should give a new subject a free color, not a wrapped subject's", async () => {
    const channels = await createChannels(PALETTE.length + 2);
    const { colors } = await setup(channels);
    const holders: Holder[] = [];
    for (const ch of channels.slice(0, PALETTE.length + 1)) {
      const h = await hold(ch);
      await assigned(colors, h.subject);
      holders.push(h);
    }
    const wrapped = holders[PALETTE.length];
    const released = holders.slice(0, PALETTE.length);
    await Promise.all(released.map(async (h) => await h.release()));
    // A release can move the wrapped subject to the color it frees.
    await expect
      .poll(
        () => released.every((h) => color.equals(colors.get(h.subject), DEFAULT_COLOR)),
        POLL,
      )
      .toBe(true);
    const next = await hold(channels[PALETTE.length + 1]);
    const nextColor = await assigned(colors, next.subject);
    expect(color.equals(nextColor, colors.get(wrapped.subject))).toBe(false);
  });

  it("should part subjects that share a color once a color frees up", async () => {
    const channels = await createChannels(PALETTE.length + 1);
    const { colors } = await setup(channels);
    const holders: Holder[] = [];
    for (const ch of channels) {
      const h = await hold(ch);
      await assigned(colors, h.subject);
      holders.push(h);
    }
    const [first, second] = holders;
    const wrapped = holders[PALETTE.length];
    expect(color.equals(colors.get(wrapped.subject), colors.get(first.subject))).toBe(
      true,
    );
    await second.release();
    await expect
      .poll(
        () => color.equals(colors.get(wrapped.subject), colors.get(first.subject)),
        POLL,
      )
      .toBe(false);
  });

  it("should part subjects that collide when the series colors shrink", async () => {
    const channels = await createChannels(PALETTE.length);
    const { colors, setSeries } = await setup(channels);
    const holders: Holder[] = [];
    for (const ch of channels) {
      const h = await hold(ch);
      await assigned(colors, h.subject);
      holders.push(h);
    }
    const [first, second, third] = holders;
    await second.release();
    await expect
      .poll(() => color.equals(colors.get(second.subject), DEFAULT_COLOR), POLL)
      .toBe(true);
    setSeries(PALETTE.slice(0, 2));
    expect(color.equals(colors.get(first.subject), colors.get(third.subject))).toBe(
      false,
    );
  });

  it("should keep subjects apart when the same series colors arrive again", async () => {
    const [first, second] = await createChannels(2);
    const { colors, setSeries } = await setup([first, second]);
    const held = await hold(first);
    const heldColor = await assigned(colors, held.subject);
    setSeries(PALETTE.map((c) => color.construct(color.hex(c))));
    const next = await hold(second);
    const nextColor = await assigned(colors, next.subject);
    expect(color.equals(nextColor, heldColor)).toBe(false);
  });

  it("should color a subject once the series colors load", async () => {
    const [ch] = await createChannels(1);
    const { colors, setSeries, holds } = await setup([ch], []);
    const { subject } = await hold(ch);
    await expect.poll(() => holds(subject), POLL).toBe(true);
    expect(color.equals(colors.get(subject), DEFAULT_COLOR)).toBe(true);
    setSeries(PALETTE);
    expect(color.equals(colors.get(subject), DEFAULT_COLOR)).toBe(false);
  });

  it("should notify subscribers when the assignment changes", async () => {
    const [ch] = await createChannels(1);
    const { colors } = await setup([ch]);
    const handler = vi.fn();
    colors.onChange(handler);
    await hold(ch);
    await expect.poll(() => handler.mock.calls.length > 0, POLL).toBe(true);
  });

  describe("setOverrides", SUITE, () => {
    it("should prefer an override over the assigned color", async () => {
      const [ch] = await createChannels(1);
      const { colors } = await setup([ch]);
      const { subject } = await hold(ch);
      await assigned(colors, subject);
      const override = color.construct("#123456");
      colors.setOverrides({ [subject.key]: override });
      expect(color.equals(colors.get(subject), override)).toBe(true);
    });

    it("should share an override between the subjects of a source", async () => {
      const [a, b] = await createChannels(2);
      const { colors } = await setup([a, b]);
      const source = schematic.resourceID(uuid.create());
      const first = await hold(a, source);
      const second = await hold(b, source);
      const firstColor = await assigned(colors, first.subject);
      const secondColor = await assigned(colors, second.subject);
      expect(color.equals(firstColor, secondColor)).toBe(false);
      const override = color.construct("#123456");
      colors.setOverrides({ [control.colorKey(first.subject)]: override });
      expect(color.equals(colors.get(first.subject), override)).toBe(true);
      expect(color.equals(colors.get(second.subject), override)).toBe(true);
    });

    it("should notify subscribers when the overrides change", async () => {
      const { colors } = await setup([]);
      const handler = vi.fn();
      colors.onChange(handler);
      colors.setOverrides({ valve: color.construct("#123456") });
      expect(handler).toHaveBeenCalledTimes(1);
    });

    it("should not notify subscribers when the overrides are unchanged", async () => {
      const { colors } = await setup([]);
      colors.setOverrides({ valve: color.construct("#123456") });
      const handler = vi.fn();
      colors.onChange(handler);
      colors.setOverrides({ valve: color.construct("#123456") });
      expect(handler).not.toHaveBeenCalled();
    });
  });
});
