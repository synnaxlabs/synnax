// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  channel,
  DataType,
  type framer,
  type label,
  type retention,
} from "@synnaxlabs/client";
import { createTestClient, requestsTo, spyOnSend } from "@synnaxlabs/client/testutil";
import { Panel } from "@synnaxlabs/pluto";
import { Size, TimeRange, TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { expectAlways, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  renderHook,
  type RenderHookResult,
  waitFor,
} from "@testing-library/react";
import { createElement, type PropsWithChildren, type ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { createTestLabel } from "@/platform/label/testutil";
import { createTestRange } from "@/platform/range/testutil";
import { Retention } from "@/platform/retention";
import { Session } from "@/session";
import { createConsoleWrapper, renderHookWithConsole } from "@/testutil";

const client = createTestClient();

/**
 * Creates channels with a sample a day up to now. Each sample takes 8 B, and one set of
 * timestamps of 8 B a day is for all of them.
 */
const createDaily = async (days: number, count = 1): Promise<channel.Key[]> => {
  const channels = await client.channels.create(
    Array.from({ length: count }, () => ({
      name: uniqueName("daily"),
      dataType: DataType.FLOAT64,
    })),
  );
  const now = TimeStamp.now();
  const time = Array.from({ length: days }, (_, i) =>
    now.sub(TimeSpan.days(days - 1 - i)),
  );
  const samples = time.map((_, i) => i);
  const keys = channels.map(({ key }) => key);
  await client.write(time[0], {
    time,
    ...Object.fromEntries(keys.map((key) => [key, samples])),
  });
  return keys;
};

/** Creates a rule with no exceptions: other specs create ranges on the same Core. */
const createRule = async (
  key: channel.Key,
  init: Omit<retention.CreateInput, "target">,
): Promise<void> => {
  const target = channel.resourceID(key);
  const rule = await client.retentionRules.create({ target, keepLonger: [], ...init });
  onTestFinished(async () => await client.retentionRules.delete(rule.key));
};

const loadTrend = async (keys: channel.Key[]): Promise<Retention.Trend> => {
  const usage: framer.DiskUsage = await client.diskUsage(keys);
  const { result } = await renderHookWithConsole(
    () => Retention.useTrend(Retention.useTree().tree, usage),
    { client },
  );
  return await waitFor(() => {
    const { trend, error } = result.current;
    if (error != null) throw error;
    if (trend == null) throw new Error("no trend yet");
    return trend;
  });
};

interface TabTrend extends Pick<
  RenderHookResult<Retention.TrendResult, unknown>,
  "result"
> {
  /** @returns the channels of each request for sizes, since the last call. */
  takeAsked: () => string[];
  show: () => void;
}

/** Loads the forecast in a hidden tab, for the rules and channels as they are now. */
const renderInTab = async (keys: channel.Key[]): Promise<TabTrend> => {
  const usage = await client.diskUsage(keys);
  // Specs of other files change the rules of the same Core.
  const { result: loaded } = await renderHookWithConsole(() => Retention.useTree(), {
    client,
  });
  const tree = await waitFor(() => {
    if (loaded.current.tree == null) throw new Error("no tree yet");
    return loaded.current.tree;
  });
  const { wrapper: Console, store } = await createConsoleWrapper({ client });
  const [panel, tab] = [uuid.create(), uuid.create()];
  const Tab = ({ children }: PropsWithChildren): ReactElement =>
    createElement(
      Console,
      null,
      createElement(Panel.TabScope.Provider, { value: tab }, children),
    );
  const send = spyOnSend(client);
  onTestFinished(() => send.mockRestore());
  const { result } = renderHook(() => Retention.useTrend(tree, usage), {
    wrapper: Tab,
  });
  await waitFor(() => expect(result.current.trend).toBeDefined());
  return {
    result,
    takeAsked: () => {
      const asked = requestsTo(send, "/frame/disk-usage") as framer.DiskUsageRequest[];
      send.mockClear();
      return asked.map(({ keys }) => keys.toSorted().join());
    },
    show: () =>
      act(() => {
        store.dispatch(Session.Panel.select({ key: panel }));
        store.dispatch(
          Session.Panel.internalSelectTab({
            key: panel,
            tabKey: tab,
            otherTabKeys: [],
          }),
        );
      }),
  };
};

/** Names the time until 16 B a day fill the room for the days. */
const nameFill = (trend: Retention.Trend, days: number): string =>
  Retention.nameFill(trend, Size.bytes(16 * days));

describe("useTrend", () => {
  it("should go on at the rate of the last days when no rule applies", async () => {
    const trend = await loadTrend(await createDaily(40));
    expect(Retention.nameGrowth(trend)).toBe("About 16 B of new data a day.");
    expect(nameFill(trend, 1)).toBe("Full in about 1 day");
    expect(nameFill(trend, 10)).toBe("Full in about 10 days");
    expect(nameFill(trend, 21)).toBe("Full in about 3 weeks");
    expect(nameFill(trend, 91)).toBe("Full in about 3 months");
    expect(nameFill(trend, 1000)).toBe("Full in more than a year");
  });

  it("should count only the days that hold data", async () => {
    const trend = await loadTrend(await createDaily(10));
    expect(nameFill(trend, 20)).toBe("Full in about 3 weeks");
  });

  it("should not forecast from a few days of data", async () => {
    const trend = await loadTrend(await createDaily(3));
    expect(nameFill(trend, 10)).toBe("Not enough data yet for a forecast");
  });

  /** Creates a channel with a sample a minute in the last hour: 960 B. */
  const createHour = async (): Promise<channel.Key> => {
    const { key } = await client.channels.create({
      name: uniqueName("hour"),
      dataType: DataType.FLOAT64,
    });
    const start = TimeStamp.now().sub(TimeSpan.HOUR);
    const time = Array.from({ length: 60 }, (_, i) => start.add(TimeSpan.minutes(i)));
    await client.write(start, { time, [key]: time.map((_, i) => i) });
    return key;
  };

  it("should name no rate before the data covers a day", async () => {
    const trend = await loadTrend([await createHour()]);
    expect(Retention.nameGrowth(trend)).toBe("The saved data covers less than a day.");
    expect(nameFill(trend, 1)).toBe("Not enough data yet for a forecast");
  });

  it("should leave channels with less than a day of data out of the rate", async () => {
    const [[old], hour] = await Promise.all([createDaily(40), createHour()]);
    await createRule(hour, { keep: TimeSpan.days(60) });
    const trend = await loadTrend([old, hour]);
    expect(Retention.nameGrowth(trend)).toBe(
      "About 16 B of new data a day. Channels with less than a day of data do not count.",
    );
  });

  it("should name no rate when only the new data covers less than a day", async () => {
    const { key } = await client.channels.create({
      name: uniqueName("old"),
      dataType: DataType.FLOAT64,
    });
    const time = [TimeStamp.now().sub(TimeSpan.days(100))];
    await client.write(time[0], { time, [key]: [1] });
    const hour = await createHour();
    await createRule(hour, { keep: TimeSpan.days(60) });
    const trend = await loadTrend([key, hour]);
    expect(Retention.nameGrowth(trend)).toBe("The new data covers less than a day.");
  });

  it("should name the rate of data that a rule keeps for less than a day", async () => {
    const hour = await createHour();
    await createRule(hour, { keep: TimeSpan.HOUR });
    // The hour is all that the rule keeps, so it is a full window of data.
    const trend = await loadTrend([hour]);
    expect(Retention.nameGrowth(trend)).toMatch(
      /^About 2[23](\.\d)? KB of new data a day\./,
    );
  });

  it("should say so when there is no new data", async () => {
    const { key } = await client.channels.create({
      name: uniqueName("old"),
      dataType: DataType.FLOAT64,
    });
    const time = [TimeStamp.now().sub(TimeSpan.days(100))];
    await client.write(time[0], { time, [key]: [1] });
    const trend = await loadTrend([key]);
    expect(Retention.nameGrowth(trend)).toBe("No new data in the last 30 days.");
    expect(nameFill(trend, 1)).toBe("Not filling up");
  });

  it("should stay level when a rule deletes as much as comes in", async () => {
    const [key] = await createDaily(40);
    await createRule(key, { keep: TimeSpan.days(10) });
    const trend = await loadTrend([key]);
    expect(Retention.nameGrowth(trend)).toBe(
      "About 16 B of new data a day. Retention rules delete 16 B a day.",
    );
    expect(nameFill(trend, 1)).toBe("Not filling up");
  });

  it("should grow until the data is as old as the rule lets it be", async () => {
    const [key] = await createDaily(40);
    await createRule(key, { keep: TimeSpan.days(60) });
    const trend = await loadTrend([key]);
    expect(Retention.nameGrowth(trend)).toBe(
      "About 16 B of new data a day. Retention rules will delete 16 B a day.",
    );
    expect(nameFill(trend, 10)).toBe("Full in about 10 days");
    expect(nameFill(trend, 30)).toBe("Not filling up");
  });

  it("should count the data that an exception keeps", async () => {
    const [key] = await createDaily(40);
    const now = TimeStamp.now();
    await createTestRange(client, {
      timeRange: new TimeRange(now.sub(TimeSpan.days(50)), now.add(TimeSpan.DAY)),
    });
    await createRule(key, { keep: TimeSpan.days(10), keepLonger: [{}] });
    const trend = await loadTrend([key]);
    expect(Retention.nameGrowth(trend)).toBe("About 16 B of new data a day.");
    expect(nameFill(trend, 10)).toBe("Full in about 10 days");
  });

  it("should count once the timestamps that channels with two rules share", async () => {
    const keys = await createDaily(40, 2);
    await createRule(keys[0], { keep: TimeSpan.days(60) });
    const trend = await loadTrend(keys);
    // The channel with no rule keeps the timestamps.
    expect(Retention.nameGrowth(trend)).toBe(
      "About 24 B of new data a day. Retention rules will delete 8 B a day.",
    );
    expect(nameFill(trend, 15)).toBe("Full in about 10 days");
  });

  describe("when an exception outlasts the longer of two rules", () => {
    const createShared = async (): Promise<[channel.Key[], label.Key]> => {
      const keys = await createDaily(40, 2);
      const tag = await createTestLabel(client);
      await createRule(keys[0], {
        keep: TimeSpan.days(10),
        keepLonger: [{ label: tag.key }],
      });
      await createRule(keys[1], { keep: TimeSpan.days(60) });
      return [keys, tag.key];
    };

    it("should keep the shared timestamps for it in its ranges", async () => {
      const [keys, tag] = await createShared();
      const now = TimeStamp.now();
      await createTestRange(client, {
        timeRange: new TimeRange(now.sub(TimeSpan.days(50)), now.add(TimeSpan.DAY)),
        labels: [tag],
      });
      expect(Retention.nameGrowth(await loadTrend(keys))).toBe(
        "About 24 B of new data a day. Retention rules will delete 8 B a day.",
      );
    });

    it("should ask the Core once about each set of channels", async () => {
      const [keys, tag] = await createShared();
      const now = TimeStamp.now();
      // One rule keeps its data longest in the range, and the other one outside of it.
      await createTestRange(client, {
        timeRange: new TimeRange(now.sub(TimeSpan.days(20)), now.add(TimeSpan.DAY)),
        labels: [tag],
      });
      const { takeAsked } = await renderInTab(keys);
      const [first, second] = keys.toSorted();
      expect(takeAsked().toSorted()).toEqual(
        [`${first}`, `${first},${second}`, `${second}`].toSorted(),
      );
    });

    it("should keep them for the longer rule outside of its ranges", async () => {
      const [keys] = await createShared();
      const trend = await loadTrend(keys);
      expect(Retention.nameGrowth(trend)).toBe(
        "About 24 B of new data a day. Retention rules delete 24 B a day.",
      );
      // The longer rule keeps 960 B, and the other 80 B: 80 B more than there is now.
      expect(nameFill(trend, 4)).toBe("Full in about 3 weeks");
      expect(nameFill(trend, 10)).toBe("Not filling up");
    });
  });

  describe("when it is open for a while", () => {
    /** Longer than the wait between two loads. */
    const waitLong = async (): Promise<void> =>
      await act(async () => {
        await vi.advanceTimersByTimeAsync(TimeSpan.minutes(6).milliseconds);
      });

    // The client compares the date with the one of the Core, so the date stays real.
    const fakeTimers = (): void => {
      vi.useFakeTimers({
        toFake: ["setTimeout", "clearTimeout", "performance"],
        shouldAdvanceTime: true,
      });
      onTestFinished(() => {
        vi.useRealTimers();
      });
    };

    const expectNoneAsked = async ({ takeAsked }: TabTrend): Promise<void> =>
      await expectAlways(
        () => expect(takeAsked()).toEqual([]),
        TimeSpan.milliseconds(300),
      );

    it("should load again only while its tab shows", async () => {
      const keys = await createDaily(10);
      fakeTimers();
      const tab = await renderInTab(keys);
      const { result, takeAsked, show } = tab;
      const { trend } = result.current;
      takeAsked();
      await waitLong();
      await expectNoneAsked(tab);
      expect(result.current.trend).toBe(trend);
      show();
      // Its forecast is older than the wait, so it loads again at once.
      await waitFor(() => expect(result.current.trend).not.toBe(trend));
    });

    it("should count a new range from the next load", async () => {
      const [key] = await createDaily(40);
      await createRule(key, { keep: TimeSpan.days(10), keepLonger: [{}] });
      fakeTimers();
      const tab = await renderInTab([key]);
      const { result, takeAsked, show } = tab;
      show();
      takeAsked();
      const now = TimeStamp.now();
      await createTestRange(client, {
        timeRange: new TimeRange(now.sub(TimeSpan.days(50)), now.add(TimeSpan.DAY)),
      });
      await expectNoneAsked(tab);
      await waitLong();
      await waitFor(() =>
        expect(Retention.nameGrowth(result.current.trend!)).toBe(
          "About 16 B of new data a day.",
        ),
      );
    });
  });
});
