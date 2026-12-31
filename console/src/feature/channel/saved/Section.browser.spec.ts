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
  framer,
  group,
  lineplot,
  panel,
  ranger,
  type retention,
} from "@synnaxlabs/client";
import {
  createTestClient,
  createTestClientWithPolicy,
  failRequests,
} from "@synnaxlabs/client/testutil";
import { staticWindow, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { assertDefined, uniqueName } from "@synnaxlabs/x/testutil";
import {
  act,
  fireEvent,
  renderHook,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { preloadOverview, renderOverview } from "@/feature/channel/overview/testutil";
import {
  click,
  drag,
  findDownloadDialog,
  type Surface,
} from "@/platform/framer/testutil";
import { findButton, isModalDrawn } from "@/platform/modals/testutil";
import { SavedData } from "@/platform/saved-data";
import { createTestSavedData } from "@/platform/saved-data/testutil";
import {
  createTestClientWithGrants,
  readMenuLabels,
  resolveFocusedTab,
} from "@/testutil";

const client = createTestClient();

await preloadOverview();

const TITLE = /^Saved data/;

const findSection = async (): Promise<HTMLElement> => {
  const title = await screen.findByRole("button", { name: TITLE });
  const box = title.closest<HTMLElement>(".console-section");
  assertDefined(box);
  return box;
};

/** Finds the chart once it has its bars, and the pointer at a part of its width. */
const findChart = async (): Promise<Surface> => {
  const surface = await screen.findByRole("group", { name: "Saved data over time" });
  await waitFor(() => expect(surface.querySelectorAll("svg > g")).not.toHaveLength(0));
  const { left, top, width, height } = surface.getBoundingClientRect();
  return {
    surface,
    at: (part) => ({
      clientX: left + width * part,
      clientY: top + height / 2,
      pointerId: 1,
      button: 0,
    }),
  };
};

/** The middle of the bar of a sample from 1 to 10, as a part of the width. */
const barOf = (sample: number): number => (sample - 0.5) / 10;

const samplesOf = async ({ key }: channel.Channel): Promise<number[]> =>
  Array.from(await client.read(TimeRange.MAX, key)).map(Number);

/** Clicks an action of the picked bars. The page has a "Plot" button of its own. */
const press = async (name: string): Promise<void> => {
  const button = await within(await findSection()).findByRole("button", { name });
  await act(async () => {
    fireEvent.click(button);
  });
};

/** Finds the size of the picked bars in the title of the section. */
const expectSize = async (size: string): Promise<void> => {
  await screen.findByRole("button", { name: `Saved data ${size}` });
};

const createRule = async (init: retention.CreateInput): Promise<void> => {
  const { key } = await client.retentionRules.create(init);
  onTestFinished(async () => await client.retentionRules.delete(key));
};

describe("Channel.Saved", () => {
  it("should show how much the channel saved", async () => {
    const { ch } = await createTestSavedData(client);
    await renderOverview(ch.key);
    await expectSize("80 B");
    const { surface } = await findChart();
    expect(surface.querySelectorAll("svg > g")).toHaveLength(10);
    expect(within(await findSection()).queryByText("Now")).toBeNull();
  });

  it("should end the axis now while the channel records", async () => {
    const ch = await client.channels.create({
      name: uniqueName("live"),
      dataType: DataType.FLOAT32,
    });
    const now = TimeStamp.now();
    await client.write(now, { time: [now], [ch.key]: [1] });
    await renderOverview(ch.key);
    expect(await within(await findSection()).findByText("Now")).toBeTruthy();
  });

  it("should show nothing for a channel that saved nothing", async () => {
    const ch = await client.channels.create({
      name: uniqueName("empty"),
      dataType: DataType.FLOAT32,
    });
    const usage = vi.spyOn(client, "diskUsage");
    await renderOverview(ch.key, { as: client });
    await waitFor(() => expect(usage).toHaveBeenCalled());
    await act(async () => await usage.mock.results[0].value);
    await screen.findByRole("button", { name: "Used by" });
    expect(screen.queryByRole("button", { name: TITLE })).toBeNull();
  });

  it("should say that it cannot read the sizes, and read them again", async () => {
    const { ch } = await createTestSavedData(client);
    const as = createTestClient();
    let fails = true;
    failRequests(as, (t) => fails && t === "/frame/disk-usage", new Error("down"));
    await renderOverview(ch.key, { as });
    const retry = await screen.findByText("Try again");
    fails = false;
    fireEvent.click(retry);
    await expectSize("80 B");
  });

  it("should stay out for a user who may not read the data", async () => {
    const { ch } = await createTestSavedData(client);
    const as = await createTestClientWithPolicy(client, {
      name: "channels",
      objects: [channel.TYPE_RESOURCE_ID, panel.TYPE_RESOURCE_ID],
      actions: ["retrieve", "update"],
    });
    const usage = vi.spyOn(as, "diskUsage");
    await renderOverview(ch.key, { as });
    // The rights are known once the name is open to edits.
    await waitFor(() => expect(screen.getByDisplayValue(ch.name)).toBeEnabled());
    // A load waits a moment before it starts, so a later one shows that the page had
    // its turn.
    const later = vi.fn(async () => null);
    renderHook(() => SavedData.useLoaded("later", later));
    await waitFor(() => expect(later).toHaveBeenCalled());
    expect(usage).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: TITLE })).toBeNull();
  });

  describe("retention rule", () => {
    const createFolder = async (): Promise<group.Group> =>
      await client.groups.create({ name: uniqueName("folder"), scope: "channel" });

    it("should show the rule of the folder, then that of the channel", async () => {
      const folder = await createFolder();
      await createRule({
        target: group.resourceID(folder.key),
        keep: TimeSpan.days(20000),
      });
      const { ch } = await createTestSavedData(client, { group: folder.key });
      await renderOverview(ch.key);
      await screen.findByText("Deletes after 20000 days");
      await createRule({
        target: channel.resourceID(ch.key),
        keep: TimeSpan.days(30000),
      });
      await screen.findByText("Deletes after 30000 days");
    });

    it("should open the rule of a channel that keeps its data", async () => {
      const { ch } = await createTestSavedData(client);
      await renderOverview(ch.key);
      const rule = await screen.findByText("Kept forever");
      await act(async () => {
        fireEvent.click(rule);
      });
      await waitFor(() => expect(isModalDrawn()).toBe(true));
      expect(await screen.findByText("Applies to 1 channel.")).toBeTruthy();
    });
  });

  describe("a pick", () => {
    it("should delete only the data that the user drags over", async () => {
      const { ch } = await createTestSavedData(client);
      await renderOverview(ch.key);
      drag(await findChart(), barOf(3), barOf(5));
      // The samples and their times, which is what a delete takes.
      await expectSize("48 B");
      await press("Delete data");
      const button = await waitFor(() => {
        const found = findButton(/^Delete 48 B/);
        expect(found.getAttribute("aria-disabled")).toBeNull();
        return found;
      });
      await act(async () => {
        fireEvent.click(button);
      });
      await waitFor(async () =>
        expect(await samplesOf(ch)).toEqual([1, 2, 6, 7, 8, 9, 10]),
      );
    });

    it("should take a drag from right to left, and past the end of the chart", async () => {
      const { ch } = await createTestSavedData(client);
      await renderOverview(ch.key);
      const chart = await findChart();
      drag(chart, barOf(3), -0.2);
      await expectSize("48 B");
      drag(chart, barOf(9), 1.2);
      await expectSize("32 B");
    });

    it("should take one bar on a click, and leave it on the next", async () => {
      const { ch } = await createTestSavedData(client);
      await renderOverview(ch.key);
      const { surface, at } = await findChart();
      click(surface, at(barOf(4)));
      await expectSize("16 B");
      click(surface, at(barOf(4)));
      await expectSize("80 B");
    });

    it.each([
      ["Escape", (el: HTMLElement) => fireEvent.keyDown(el, { key: "Escape" })],
      ["Clear", () => fireEvent.click(screen.getByRole("button", { name: "Clear" }))],
    ])("should go on %s", async (_, clear) => {
      const { ch } = await createTestSavedData(client);
      await renderOverview(ch.key);
      const { surface, at } = await findChart();
      click(surface, at(barOf(4)));
      await expectSize("16 B");
      clear(surface);
      await expectSize("80 B");
      expect(screen.queryByRole("button", { name: "Delete data" })).toBeNull();
    });

    it("should show no size when the Core cannot say it", async () => {
      const { ch } = await createTestSavedData(client);
      const as = createTestClient();
      let fails = false;
      failRequests(
        as,
        (t) => fails && t === "/frame/delete/preview",
        new Error("down"),
      );
      await renderOverview(ch.key, { as });
      const { surface, at } = await findChart();
      click(surface, at(barOf(4)));
      await expectSize("16 B");
      fails = true;
      drag({ surface, at }, barOf(6), barOf(8));
      // That of the bar before would be wrong.
      await screen.findByRole("button", { name: "Saved data" });
    });

    it("should show the time under a drag with no data, and pick nothing", async () => {
      const { ch, at: timeOf } = await createTestSavedData(client);
      await client.delete([ch.key], new TimeRange(timeOf(4), timeOf(8)));
      await renderOverview(ch.key);
      const { surface, at } = await findChart();
      const queryBand = () =>
        surface.querySelector(".console-channel-saved-history__band");
      fireEvent.pointerDown(surface, at(barOf(5)));
      fireEvent.pointerMove(surface, at(barOf(7)));
      expect(queryBand()).not.toBeNull();
      expect(screen.queryByRole("button", { name: "Clear" })).toBeNull();
      fireEvent.pointerUp(surface, at(barOf(7)));
      expect(queryBand()).toBeNull();
      // The time of the pick is that of its data, not that of the drag.
      drag({ surface, at }, barOf(5), barOf(9));
      await expectSize("32 B");
    });

    it("should plot the picked time", async () => {
      const { ch, between } = await createTestSavedData(client);
      const { store } = await renderOverview(ch.key);
      drag(await findChart(), barOf(3), barOf(5));
      await press("Plot");
      const key = await waitFor(async () => {
        const tab = await resolveFocusedTab(store, client);
        if (tab?.variant !== "resource" || tab.resource.type !== "lineplot")
          throw new Error("no plot has the focus");
        return tab.resource.key;
      });
      const { ranges } = await client.linePlots.retrieve({ key });
      expect(ranges).toMatchObject([
        { variant: "window", window: staticWindow(between(3, 6)) },
      ]);
    });

    it("should create a range of the picked time", async () => {
      const { ch, between } = await createTestSavedData(client);
      await renderOverview(ch.key);
      drag(await findChart(), barOf(3), barOf(5));
      await press("Create range");
      const name = uniqueName("firing");
      fireEvent.change(await screen.findByPlaceholderText("Range name"), {
        target: { value: name },
      });
      const save = await waitFor(() => findButton(/^Create/));
      await act(async () => {
        fireEvent.click(save);
      });
      const range = await waitFor(async () => await client.ranges.retrieve({ name }));
      expect(range.timeRange).toEqual(between(3, 6));
    });

    it("should download the picked time", async () => {
      const { ch } = await createTestSavedData(client);
      await renderOverview(ch.key);
      drag(await findChart(), barOf(3), barOf(5));
      await press("Download data");
      const dialog = await findDownloadDialog();
      expect(await within(dialog).findByText(/^48 B of saved data/)).toBeTruthy();
    });

    it("should offer only what the user may do", async () => {
      const { ch } = await createTestSavedData(client);
      const as = await createTestClientWithGrants(client, {
        retrieve: [
          channel.TYPE_RESOURCE_ID,
          framer.TYPE_RESOURCE_ID,
          panel.TYPE_RESOURCE_ID,
          lineplot.TYPE_RESOURCE_ID,
          ranger.TYPE_RESOURCE_ID,
        ],
      });
      await renderOverview(ch.key, { as });
      const { surface, at } = await findChart();
      expect(screen.queryByText("Kept forever")).toBeNull();
      click(surface, at(barOf(4)));
      await screen.findByRole("button", { name: "Download data" });
      for (const name of ["Plot", "Create range", "Delete data"])
        expect(within(await findSection()).queryByRole("button", { name })).toBeNull();
      // The size is what a delete takes, so there is none to show.
      expect(screen.getByRole("button", { name: "Saved data" })).toBeTruthy();
    });
  });

  describe("context menu", () => {
    const open = async (part: number): Promise<void> => {
      const { surface, at } = await findChart();
      fireEvent.contextMenu(surface, at(part));
      await waitFor(() => readMenuLabels());
    };

    it("should act on the bar under the pointer alone", async () => {
      const { ch } = await createTestSavedData(client);
      await renderOverview(ch.key);
      await open(barOf(4));
      expect(readMenuLabels()).toEqual([
        ["Plot", "Create range", "Download data", "Delete data"],
        ["Reload Console"],
      ]);
      await expectSize("16 B");
    });

    it("should be that of the page where there is no data", async () => {
      const { ch, at: timeOf } = await createTestSavedData(client);
      await client.delete([ch.key], new TimeRange(timeOf(4), timeOf(8)));
      await renderOverview(ch.key);
      await open(barOf(6));
      await waitFor(() => expect(readMenuLabels().flat()).toContain("Retention rule"));
      await expectSize("48 B");
    });
  });
});
