// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { channel, DataType, framer } from "@synnaxlabs/client";
import {
  createRequestHold,
  createTestClient,
  failRequests,
  newCalculatedChannel,
} from "@synnaxlabs/client/testutil";
import type { Status } from "@synnaxlabs/lyra/status";
import { TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { createElement } from "react";
import {
  afterEach,
  beforeEach,
  describe,
  expect,
  it,
  onTestFinished,
  vi,
} from "vitest";

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "web" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { searchChooser } from "@/platform/channel/testutil";
import { Framer } from "@/platform/framer";
import {
  chooseTime,
  clickRange,
  createTestClientWithOldList,
  drag,
  findDownloadDialog,
  findSurface,
  listedTimes,
  typeTime,
} from "@/platform/framer/testutil";
import {
  findButton,
  renderModalOpener,
  type RenderModalOpenerOptions,
} from "@/platform/modals/testutil";
import { createTestRange } from "@/platform/range/testutil";
import {
  createTestSavedData,
  type TestSavedData,
} from "@/platform/saved-data/testutil";
import {
  captureBrowserDownloads,
  type CapturedDownloads,
  CaptureStatuses,
  createTestClientWithGrants,
  fakeSaveFileHandle,
  getIconButton,
  hideSaveFilePicker,
  installSaveFilePicker,
  removeSaveFilePicker,
  resizePage,
} from "@/testutil";

const SLOW_DOWNLOAD_WARNING =
  "Large downloads are faster when the Console runs in Google Chrome or Microsoft Edge.";
const INSECURE_DOWNLOAD_WARNING =
  "Large downloads are faster when the Console is served over HTTPS and runs in Google Chrome or Microsoft Edge.";
const NO_DATA = "No saved data at this time";
const BACKWARD = "The end time is before the start time";
const ALL = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];

const client = createTestClient();

const open = async (
  params: Partial<Framer.DownloadModalParams>,
  options: RenderModalOpenerOptions = {},
): Promise<HTMLElement> => {
  // The browser opens at the size of a phone, where the timeline sits below the list.
  await resizePage(1440, 900);
  await renderModalOpener(Framer.useDownloadModal, [{ name: "export", ...params }], {
    client,
    ...options,
  });
  return await findDownloadDialog();
};

const isEnabled = (): boolean =>
  findButton("Download").getAttribute("aria-disabled") !== "true";

/** Presses Download once it takes a click. */
const pressDownload = async (): Promise<void> => {
  await waitFor(() => expect(isEnabled()).toBe(true));
  await act(async () => {
    fireEvent.click(findButton("Download"));
  });
};

describe("useDownloadModal", () => {
  let downloads: CapturedDownloads;
  beforeEach(() => {
    downloads = captureBrowserDownloads();
  });
  afterEach(() => {
    vi.restoreAllMocks();
    mocks.engine = "web";
  });

  /** Downloads a CSV file. @returns its lines. */
  const downloadLines = async (): Promise<string[]> => {
    await pressDownload();
    await waitFor(() => expect(downloads.blobs).toHaveLength(1));
    return (await downloads.blobs[0].text()).trim().split("\n");
  };

  /** Downloads a CSV file. @returns the samples of its last channel. */
  const downloadSamples = async (): Promise<number[]> =>
    (await downloadLines()).slice(1).map((line) => Number(line.split(",").at(-1)));

  describe("time that it opens on", () => {
    it("should open on the last hour that has saved data", async () => {
      const { ch, at } = await createTestSavedData(client);
      const before = [at(-7200), at(-1800)];
      await client.write(before[0], { time: before, [ch.key]: [-2, -1] });
      await open({ channels: [ch.key] });
      expect(await downloadSamples()).toEqual([-1, ...ALL]);
    });

    it("should open on the last hour for a plot that has no time", async () => {
      const { ch } = await createTestSavedData(client);
      await open({ channels: [ch.key], timeRanges: [] });
      expect(await downloadSamples()).toEqual(ALL);
    });

    it("should keep the time of a range, and choose no channel", async () => {
      const { ch, between } = await createTestSavedData(client);
      const range = await createTestRange(client, { timeRange: between(3, 6) });
      const dialog = await open({ ranges: [range.key] });
      expect(
        await within(dialog).findByRole("button", { name: `Range ${range.name}` }),
      ).toBeTruthy();
      expect(screen.getByText("Nothing selected")).toBeTruthy();
      expect(screen.getByText("Select channels to see their saved data")).toBeTruthy();
      expect(isEnabled()).toBe(false);
      await searchChooser(ch.name);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Select 1 match" }));
      expect(await downloadSamples()).toEqual([3, 4, 5]);
    });

    it("should read a range that still runs up to the download", async () => {
      const { ch } = await createTestSavedData(client);
      // A float of this start rounds up past it.
      const start = new TimeStamp((TimeStamp.now().valueOf() / 256n) * 256n + 200n);
      await client.write(start, { time: [start], [ch.key]: [11] });
      const range = await createTestRange(client, {
        timeRange: new TimeRange(start, TimeStamp.MAX),
      });
      await open({ channels: [ch.key], ranges: [range.key] });
      await waitFor(() => expect(isEnabled()).toBe(true));
      const late = TimeStamp.now().add(TimeSpan.SECOND);
      await client.write(late, { time: [late], [ch.key]: [12] });
      expect(await downloadSamples()).toEqual([11, 12]);
    });

    it.each([
      ["has no start yet", (_: TestSavedData) => TimeStamp.MAX, [5, 6, 7, 8, 9, 10]],
      ["is planned", ({ at }: TestSavedData) => at(8), [8, 9, 10]],
    ])("should take a time that %s and has no end", async (_, startOf, samples) => {
      const saved = await createTestSavedData(client);
      const { ch, at } = saved;
      await open(
        {
          channels: [ch.key],
          timeRanges: [new TimeRange(startOf(saved), TimeStamp.MAX)],
        },
        { clock: () => at(5) },
      );
      await waitFor(() => expect(isEnabled()).toBe(true));
      expect(screen.queryByText(BACKWARD)).toBeNull();
      expect(await downloadSamples()).toEqual(samples);
    });
  });

  describe("fields", () => {
    it("should set the length of the last time", async () => {
      const { ch, at } = await createTestSavedData(client);
      await client.write(at(-1800), { time: [at(-1800)], [ch.key]: [-1] });
      const dialog = await open({ channels: [ch.key] });
      await chooseTime("1min");
      expect(await downloadSamples()).toEqual(ALL);
      expect(dialog.isConnected).toBe(false);
    });

    it("should take a length of the last time that is typed", async () => {
      const { ch } = await createTestSavedData(client);
      await open({ channels: [ch.key] });
      await typeTime(findButton("Other"), "3s");
      expect(await downloadSamples()).toEqual([8, 9, 10]);
    });

    it("should not take a last time of zero", async () => {
      const { ch } = await createTestSavedData(client);
      await open({ channels: [ch.key] });
      await typeTime(findButton("Other"), "0s");
      expect(await screen.findByText("Must be longer than 0s")).toBeTruthy();
      expect(await downloadSamples()).toEqual(ALL);
    });

    it("should read between two typed times", async () => {
      const { ch, at, between } = await createTestSavedData(client);
      await open({ channels: [ch.key], timeRanges: [between(1, 9)] });
      await typeTime(await screen.findByLabelText("Start time"), at(3));
      await typeTime(await screen.findByLabelText("End time"), at(6));
      expect(await downloadSamples()).toEqual([3, 4, 5]);
    });

    it("should not take an end that is before the start", async () => {
      const { ch, at, between } = await createTestSavedData(client);
      await open({ channels: [ch.key], timeRanges: [between(3, 6)] });
      await waitFor(() => expect(isEnabled()).toBe(true));
      await typeTime(await screen.findByLabelText("End time"), at(1));
      expect(await screen.findByText(BACKWARD)).toBeTruthy();
      expect(isEnabled()).toBe(false);
    });

    it("should start typed times from the time that it shows", async () => {
      const { ch, between } = await createTestSavedData(client);
      const range = await createTestRange(client, { timeRange: between(3, 6) });
      await open({ channels: [ch.key], ranges: [range.key] });
      await waitFor(() => expect(isEnabled()).toBe(true));
      await chooseTime("Between");
      expect(await downloadSamples()).toEqual([3, 4, 5]);
    });

    it("should start typed times from the start of the first of several ranges", async () => {
      const { ch } = await createTestSavedData(client);
      const minute = TimeStamp.now().sub(TimeSpan.MINUTE).valueOf();
      // A float of this start rounds up past it.
      const start = new TimeStamp((minute / 256n) * 256n + 200n);
      const at = (second: number): TimeStamp => start.add(TimeSpan.seconds(second));
      const time = [at(0), at(3), at(5)];
      await client.write(start, { time, [ch.key]: [11, 12, 13] });
      const ranges = await Promise.all([
        createTestRange(client, { timeRange: new TimeRange(at(0), at(1)) }),
        createTestRange(client, { timeRange: new TimeRange(at(5), at(6)) }),
      ]);
      await open({ channels: [ch.key], ranges: ranges.map(({ key }) => key) });
      await waitFor(() => expect(listedTimes()).toHaveLength(2));
      await chooseTime("Between");
      expect(await downloadSamples()).toEqual([11, 12, 13]);
    });

    it("should keep the time of a plot while the user looks at another one", async () => {
      const { ch, between } = await createTestSavedData(client);
      await open({ channels: [ch.key], timeRanges: [between(3, 6)] });
      await chooseTime("Last");
      await chooseTime("Between");
      expect(await downloadSamples()).toEqual([3, 4, 5]);
    });

    it.each(["Last", "All time"])(
      "should read data that is saved after the dialog opens for the time %s",
      async (kind) => {
        const { ch, at } = await createTestSavedData(client);
        await open({ channels: [ch.key] });
        await chooseTime(kind);
        await waitFor(() => expect(isEnabled()).toBe(true));
        await client.write(at(11), { time: [at(11)], [ch.key]: [11] });
        expect(await downloadSamples()).toEqual([...ALL, 11]);
      },
    );

    it("should end the last time at the newest sample of a calculated channel", async () => {
      const { ch: input, at } = await createTestSavedData(client);
      const old = await client.channels.create({
        name: uniqueName("old"),
        dataType: DataType.FLOAT64,
      });
      await client.write(at(-7200), { time: [at(-7200)], [old.key]: [-1] });
      const calculated = await newCalculatedChannel(
        client,
        `return ${input.name} * 2`,
        uniqueName("calculated"),
      );
      await open({ channels: [old.key, calculated.key] });
      expect(await downloadSamples()).toEqual(ALL.map((sample) => sample * 2));
    });
  });

  describe("timeline", () => {
    it("should choose the time that the user drags over", async () => {
      const { ch } = await createTestSavedData(client);
      await open({ channels: [ch.key] });
      drag(await findSurface(), 0.5, 0.99);
      const samples = await downloadSamples();
      expect(samples.length).toBeGreaterThan(0);
      expect(samples.length).toBeLessThan(10);
      expect(samples).toEqual(ALL.slice(-samples.length));
    });

    it("should choose a range on a click, and add one on a click with Shift", async () => {
      const { ch, between } = await createTestSavedData(client);
      const [first, second] = await Promise.all([
        createTestRange(client, { timeRange: between(1, 4) }),
        createTestRange(client, { timeRange: between(6, 9) }),
      ]);
      const dialog = await open({ channels: [ch.key] });
      await clickRange(await findSurface(), second.name);
      expect(
        await within(dialog).findByRole("button", { name: `Range ${second.name}` }),
      ).toBeTruthy();
      expect(listedTimes()).toHaveLength(0);
      // The view follows the pick, so the other range is out of it.
      getIconButton(dialog, "expand").click();
      await clickRange(await findSurface(), first.name, { shiftKey: true });
      await waitFor(() => expect(listedTimes()).toHaveLength(2));
      expect(await downloadSamples()).toEqual([1, 2, 3, 6, 7, 8]);
    });

    it("should not go back to the time of a plot when the user drags", async () => {
      const { ch, at, between } = await createTestSavedData(client);
      await client.write(at(1000), { time: [at(1000)], [ch.key]: [11] });
      await open({ channels: [ch.key], timeRanges: [between(4, 6)] });
      await findSurface();
      fireEvent.click(findButton("Last"));
      drag(await findSurface(), 0.5, 0.9);
      expect(await screen.findByText(NO_DATA)).toBeTruthy();
      // A view that went back would put the time of the plot under this drag.
      drag(await findSurface(), 0.3, 0.99);
      expect(await downloadSamples()).toEqual([11]);
    });
  });

  describe("several times", () => {
    it("should list the ranges by name in time order, and leave one out", async () => {
      const { ch, between } = await createTestSavedData(client);
      const [late, early, middle] = await Promise.all([
        createTestRange(client, { timeRange: between(8, 10) }),
        createTestRange(client, { timeRange: between(1, 3) }),
        createTestRange(client, { timeRange: between(4, 6) }),
      ]);
      await open({
        channels: [ch.key],
        ranges: [late.key, early.key, middle.key],
      });
      await waitFor(() => expect(listedTimes()).toHaveLength(3));
      expect(listedTimes().map((button) => button.getAttribute("aria-label"))).toEqual(
        [early, middle, late].map(({ name }) => `Leave out ${name}`),
      );
      fireEvent.click(listedTimes()[1]);
      await waitFor(() => expect(listedTimes()).toHaveLength(2));
      expect(await downloadSamples()).toEqual([1, 2, 8, 9]);
    });

    it("should go on without a range that is deleted", async () => {
      const { ch, between } = await createTestSavedData(client);
      const [gone, kept] = await Promise.all([
        createTestRange(client, { timeRange: between(1, 3) }),
        createTestRange(client, { timeRange: between(4, 6) }),
      ]);
      await open({ channels: [ch.key], ranges: [gone.key, kept.key] });
      await waitFor(() => expect(listedTimes()).toHaveLength(2));
      await client.ranges.delete(gone.key);
      await waitFor(() => expect(listedTimes()).toHaveLength(0));
      expect(screen.getByRole("button", { name: `Range ${kept.name}` })).toBeTruthy();
      expect(await downloadSamples()).toEqual([4, 5]);
    });

    it("should ask for a range when all of them are deleted", async () => {
      const { ch, between } = await createTestSavedData(client);
      const ranges = await Promise.all([
        createTestRange(client, { timeRange: between(1, 3) }),
        createTestRange(client, { timeRange: between(4, 6) }),
      ]);
      await open({ channels: [ch.key], ranges: ranges.map(({ key }) => key) });
      await waitFor(() => expect(listedTimes()).toHaveLength(2));
      await client.ranges.delete(ranges.map(({ key }) => key));
      expect(await screen.findByText("Choose a range.")).toBeTruthy();
      expect(screen.queryByText("2 ranges")).toBeNull();
      expect(isEnabled()).toBe(false);
    });

    it("should count the time that two ranges share once", async () => {
      const { ch, between } = await createTestSavedData(client);
      const ranges = await Promise.all([
        createTestRange(client, { timeRange: between(1, 4) }),
        createTestRange(client, { timeRange: between(3, 6) }),
      ]);
      await open({ channels: [ch.key], ranges: ranges.map(({ key }) => key) });
      expect(await screen.findByText("5s")).toBeTruthy();
      expect(await screen.findByText("80 B of saved data")).toBeTruthy();
      expect(listedTimes()).toHaveLength(2);
      expect(await downloadSamples()).toEqual([1, 2, 3, 4, 5]);
    });

    it("should read the times of a plot in time order", async () => {
      const { ch, between } = await createTestSavedData(client);
      await open({
        channels: [ch.key],
        timeRanges: [between(6, 8), between(1, 3)],
      });
      expect(await screen.findByText("in 2 separate times")).toBeTruthy();
      expect(listedTimes()).toHaveLength(2);
      expect(await downloadSamples()).toEqual([1, 2, 6, 7]);
    });

    it("should let the user edit the time that is left", async () => {
      const { ch, at, between } = await createTestSavedData(client);
      await open({
        channels: [ch.key],
        timeRanges: [between(6, 8), between(1, 3)],
      });
      expect(screen.queryByLabelText("Start time")).toBeNull();
      fireEvent.click(listedTimes()[0]);
      await typeTime(await screen.findByLabelText("End time"), at(9));
      expect(await downloadSamples()).toEqual([6, 7, 8]);
    });

    it("should not draw long times over each other", async () => {
      const { ch, between } = await createTestSavedData(client);
      // Each one goes past midnight, in a year that is not this one.
      const timeRanges = [between(0, 100_000), between(200_000, 300_000)];
      await open({ channels: [ch.key], timeRanges });
      await waitFor(() => expect(listedTimes()).toHaveLength(2));
      const [first, second] = listedTimes().map((button) => {
        const dates = button.previousElementSibling!.getBoundingClientRect();
        expect(dates.right).toBeLessThanOrEqual(button.getBoundingClientRect().left);
        return dates;
      });
      expect(first.bottom).toBeLessThanOrEqual(second.top);
    });

    it("should scroll a long list, with the footer in view", async () => {
      const { ch, between } = await createTestSavedData(client);
      await open({
        channels: [ch.key],
        timeRanges: Array.from({ length: 60 }, (_, i) => between(i, i + 0.5)),
      });
      await waitFor(() => expect(listedTimes()).toHaveLength(60));
      const list = listedTimes()[0].parentElement!.parentElement!;
      expect(list.scrollHeight).toBeGreaterThan(list.clientHeight);
      expect(getComputedStyle(list).overflowY).toBe("auto");
      // The dialog slides to its place as it opens.
      await waitFor(() =>
        expect(findButton("Download").getBoundingClientRect().bottom).toBeLessThan(
          window.innerHeight,
        ),
      );
    });
  });

  describe("channels", () => {
    it("should say that a time holds no saved data", async () => {
      const { ch, between } = await createTestSavedData(client);
      await open({ channels: [ch.key], timeRanges: [between(20, 30)] });
      expect(await screen.findByText(NO_DATA)).toBeTruthy();
    });

    it("should say how long a time below a millisecond is", async () => {
      const { ch, at } = await createTestSavedData(client);
      const timeRange = new TimeRange(at(1), at(1).add(TimeSpan.microseconds(500)));
      await open({ channels: [ch.key], timeRanges: [timeRange] });
      expect(
        await screen.findByText(TimeSpan.microseconds(500).toString()),
      ).toBeTruthy();
    });

    it("should say that it cannot read the size of a time, and still download", async () => {
      const { ch, between } = await createTestSavedData(client);
      failRequests(
        client,
        (target, req) =>
          target === "/frame/disk-usage" &&
          (req as framer.DiskUsageRequest).timeRanges.length > 0,
        new Error("the records are gone"),
      );
      await open({ channels: [ch.key], timeRanges: [between(3, 6)] });
      // The timeline says so for its bars, and the outcome for the time.
      await waitFor(() =>
        expect(screen.getAllByText("Failed to read the saved data")).toHaveLength(2),
      );
      expect(await downloadSamples()).toEqual([3, 4, 5]);
    });

    it("should say that the ranges did not load, and still download", async () => {
      const { ch, between } = await createTestSavedData(client);
      failRequests(client, "/range/retrieve", new Error("the ranges are gone"));
      await open({ channels: [ch.key], timeRanges: [between(3, 6)] });
      expect(await screen.findByText("Failed to load the ranges")).toBeTruthy();
      expect(await downloadSamples()).toEqual([3, 4, 5]);
    });

    it("should say that the channels hold no data", async () => {
      const ch = await client.channels.create({
        name: uniqueName("empty"),
        dataType: DataType.FLOAT64,
      });
      await open({ channels: [ch.key] });
      expect(await screen.findByText("These channels have no saved data")).toBeTruthy();
    });

    it.each(["Last", "All time"])(
      "should read a calculated channel alone for the time %s",
      async (kind) => {
        const { ch } = await createTestSavedData(client);
        const calculated = await newCalculatedChannel(
          client,
          `return ${ch.name} * 2`,
          uniqueName("calculated"),
        );
        await open({ channels: [calculated.key] });
        expect(
          await screen.findByText(/^Calculated channels save no data of their own/),
        ).toBeTruthy();
        await chooseTime(kind);
        await waitFor(() => expect(isEnabled()).toBe(true));
        expect(screen.queryByText(NO_DATA)).toBeNull();
        expect(await downloadSamples()).toEqual(ALL.map((sample) => sample * 2));
      },
    );

    it("should wait for the newest sample of the channels after a change", async () => {
      const [{ ch }, { ch: other }] = await Promise.all([
        createTestSavedData(client),
        createTestSavedData(client),
      ]);
      const hold = createRequestHold((target) => target.endsWith("/frame/disk-usage"));
      const slow = createTestClient({ middleware: [hold.middleware] });
      await open({ channels: [ch.key] }, { client: slow });
      await waitFor(() => expect(isEnabled()).toBe(true));
      hold.engage();
      await searchChooser(other.name);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Select 1 match" }));
      await screen.findByText("2 selected");
      expect(isEnabled()).toBe(false);
      hold.release();
      await waitFor(() => expect(isEnabled()).toBe(true));
    });

    it("should still download when it cannot read what is saved", async () => {
      const { ch, between } = await createTestSavedData(client);
      let fails = true;
      // The list of channels asks for the sizes of all, with no keys.
      failRequests(
        client,
        (target, req) =>
          fails &&
          target === "/frame/disk-usage" &&
          (req as framer.DiskUsageRequest).keys.length > 0,
        new Error("the records are gone"),
      );
      await open({ channels: [ch.key], timeRanges: [between(3, 6)] });
      expect(await screen.findByText("the records are gone")).toBeTruthy();
      expect(isEnabled()).toBe(true);
      fails = false;
      fireEvent.click(findButton("Try again"));
      await findSurface();
      expect(await screen.findByText("48 B of saved data")).toBeTruthy();
      expect(await downloadSamples()).toEqual([3, 4, 5]);
    });

    it("should need no right to delete", async () => {
      const { ch } = await createTestSavedData(client);
      const reader = await createTestClientWithGrants(client, {
        retrieve: [channel.TYPE_RESOURCE_ID, framer.TYPE_RESOURCE_ID],
      });
      await open({ channels: [ch.key] }, { client: reader });
      await findSurface();
      expect(await downloadSamples()).toEqual(ALL);
    });

    it("should keep what the user takes out of a folder when a channel joins it", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      const [kept, taken] = await Promise.all([
        createTestSavedData(client, { name: uniqueName("kept"), group: folder.key }),
        createTestSavedData(client, { name: uniqueName("taken"), group: folder.key }),
      ]);
      await open({ folders: [folder.key] });
      expect(await screen.findByText("2 selected")).toBeTruthy();
      await searchChooser(taken.ch.name);
      fireEvent.click(await screen.findByRole("checkbox", { name: "Select 1 match" }));
      expect(await screen.findByText("1 selected")).toBeTruthy();
      const late = await client.channels.create({
        name: uniqueName("late"),
        dataType: DataType.FLOAT64,
        group: folder.key,
      });
      await searchChooser(late.name);
      const match = await screen.findByRole<HTMLInputElement>("checkbox", {
        name: "Select 1 match",
      });
      expect(match.checked).toBe(false);
      expect(screen.getByText("1 selected")).toBeTruthy();
      const [header, ...lines] = await downloadLines();
      expect(header).toEqual(`time,${kept.ch.name}`);
      expect(lines).toHaveLength(10);
    });

    it("should start with every channel of a folder when its list of channels is old", async () => {
      await createTestSavedData(client);
      const late = await createTestClientWithOldList({
        not: { dataType: { eq: DataType.VIDEO } },
        or: [{ virtual: false }, { calculated: true }],
      });
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      const { ch } = await createTestSavedData(client, { group: folder.key });
      await open({ folders: [folder.key] }, { client: late });
      expect(await screen.findByText("1 selected")).toBeTruthy();
      expect((await downloadLines())[0]).toEqual(`time,${ch.name}`);
    });

    it("should say that the channels of a folder did not load, and load them again", async () => {
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      await createTestSavedData(client, { group: folder.key });
      let fails = true;
      failRequests(
        client,
        (target, req) =>
          fails &&
          target === "/channel/retrieve" &&
          JSON.stringify(req).includes(folder.key),
        new Error("the channels are gone"),
      );
      await open({ folders: [folder.key] });
      expect(await screen.findByText("Failed to load the channels")).toBeTruthy();
      expect(isEnabled()).toBe(false);
      fails = false;
      fireEvent.click(findButton("Try again"));
      expect(await screen.findByText("1 selected")).toBeTruthy();
    });

    it("should start with no channels for an empty folder", async () => {
      const folder = await client.groups.create({
        name: uniqueName("empty"),
        scope: "channel",
      });
      await open({ folders: [folder.key] });
      expect(await screen.findByText("Nothing selected")).toBeTruthy();
      expect(isEnabled()).toBe(false);
    });

    it("should list stored and calculated channels, and no video or other virtual channel", async () => {
      const prefix = uniqueName("csv_dl_list");
      const [data, video] = await client.channels.create([
        { name: `${prefix}_data`, dataType: DataType.FLOAT64 },
        { name: `${prefix}_video`, dataType: DataType.VIDEO },
      ]);
      const plain = await client.channels.create({
        name: `${prefix}_plain`,
        dataType: DataType.FLOAT64,
        virtual: true,
      });
      const calculated = await newCalculatedChannel(
        client,
        `return ${data.name} * 2`,
        `${prefix}_calc`,
      );
      await open({});
      await searchChooser(prefix);
      const check = (name: string) => ({ name: `Select ${name}` });
      expect(await screen.findByRole("checkbox", check(data.name))).toBeTruthy();
      expect(screen.getByRole("checkbox", check(calculated.name))).toBeTruthy();
      expect(screen.queryByRole("checkbox", check(plain.name))).toBeNull();
      expect(screen.queryByRole("checkbox", check(video.name))).toBeNull();
    });

    it("should not say that a calculated channel has no data", async () => {
      const prefix = uniqueName("csv_dl_sizes");
      const { ch } = await createTestSavedData(client, { name: `${prefix}_data` });
      const calculated = await newCalculatedChannel(
        client,
        `return ${ch.name} * 2`,
        `${prefix}_calc`,
      );
      await open({});
      await searchChooser(prefix);
      const check = { name: `Select ${calculated.name}` };
      expect(await screen.findByRole("checkbox", check)).toBeTruthy();
      // One for the channel, and one for all the matches.
      await waitFor(() => expect(screen.getAllByText("80 B")).toHaveLength(2));
      expect(screen.queryByText("No data")).toBeNull();
    });
  });

  describe("file", () => {
    it("should name the file and close", async () => {
      const { ch } = await createTestSavedData(client);
      const dialog = await open({ channels: [ch.key], name: "Hotfire" });
      expect((await downloadLines())[0]).toEqual(`time,${ch.name}`);
      expect(downloads.anchors[0].download).toEqual("Hotfire.csv");
      await waitFor(() => expect(dialog.isConnected).toBe(false));
    });

    it("should download TDMS when the user picks it", async () => {
      const { ch } = await createTestSavedData(client);
      await open({ channels: [ch.key] });
      fireEvent.click(await screen.findByText("TDMS"));
      await pressDownload();
      await waitFor(() => expect(downloads.anchors).toHaveLength(1));
      expect(downloads.anchors[0].download).toEqual("export.tdms");
      const text = await downloads.blobs[0].text();
      // Each TDMS segment starts with the TDSm tag, and names the channel in its paths.
      expect(text.startsWith("TDSm")).toBe(true);
      expect(text).toContain(ch.name);
    });

    it("should hold one of each count of samples that the user sets", async () => {
      const { ch } = await createTestSavedData(client);
      await open({ channels: [ch.key] });
      const factor = screen.getByLabelText("Downsample factor");
      fireEvent.change(factor, { target: { value: "2" } });
      fireEvent.blur(factor);
      expect(await downloadSamples()).toEqual([1, 3, 5, 7, 9]);
    });

    it("should say that no Core is connected, and stay open", async () => {
      let statuses: Status.NotificationSpec[] = [];
      const extra = createElement(CaptureStatuses, {
        onStatuses: (next) => (statuses = next),
      });
      const dialog = await open({ channels: [1, 2] }, { client: null, extra });
      await pressDownload();
      await waitFor(() =>
        expect(statuses.map(({ message }) => message)).toContain(
          "Failed to download CSV data",
        ),
      );
      expect(dialog.isConnected).toBe(true);
    });
  });

  describe("warning of a slow download", () => {
    it("should not show when the browser has a save picker", async () => {
      installSaveFilePicker(async () => fakeSaveFileHandle("export.csv"));
      onTestFinished(removeSaveFilePicker);
      await open({}, { client: null });
      expect(screen.queryByText(SLOW_DOWNLOAD_WARNING)).toBeNull();
    });

    it("should not show in Tauri", async () => {
      hideSaveFilePicker();
      mocks.engine = "tauri";
      await open({}, { client: null });
      expect(screen.queryByText(SLOW_DOWNLOAD_WARNING)).toBeNull();
    });

    it("should show when the download loads the file into memory", async () => {
      hideSaveFilePicker();
      await open({}, { client: null });
      expect(screen.getByText(SLOW_DOWNLOAD_WARNING)).toBeTruthy();
    });

    it("should ask for HTTPS when the page is not a secure context", async () => {
      hideSaveFilePicker();
      const own = Object.getOwnPropertyDescriptor(window, "isSecureContext");
      Object.defineProperty(window, "isSecureContext", {
        value: false,
        configurable: true,
      });
      onTestFinished(() => {
        if (own == null) Reflect.deleteProperty(window, "isSecureContext");
        else Object.defineProperty(window, "isSecureContext", own);
      });
      await open({}, { client: null });
      expect(screen.getByText(INSECURE_DOWNLOAD_WARNING)).toBeTruthy();
      expect(screen.queryByText(SLOW_DOWNLOAD_WARNING)).toBeNull();
    });
  });
});
