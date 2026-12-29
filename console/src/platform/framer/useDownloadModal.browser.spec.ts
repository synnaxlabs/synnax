// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { createTestClient, newCalculatedChannel } from "@synnaxlabs/client/testutil";
import { id, TimeRange, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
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
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import {
  captureBrowserDownloads,
  type CapturedDownloads,
  fakeSaveFileHandle,
  hideSaveFilePicker,
  installSaveFilePicker,
  removeSaveFilePicker,
  resizePage,
} from "@/testutil";

const SLOW_DOWNLOAD_WARNING =
  "Large downloads are faster when the Console runs in Google Chrome or Microsoft Edge.";
const INSECURE_DOWNLOAD_WARNING =
  "Large downloads are faster when the Console is served over HTTPS and runs in Google Chrome or Microsoft Edge.";

const TIME_RANGE = new TimeRange(TimeStamp.seconds(0), TimeStamp.seconds(10));
const MARCH_RANGE = new TimeRange(
  new TimeStamp(new Date(2020, 2, 5, 12)),
  new TimeStamp(new Date(2020, 2, 5, 13)),
);
const JULY_RANGE = new TimeRange(
  new TimeStamp(new Date(2020, 6, 9, 12)),
  new TimeStamp(new Date(2020, 6, 9, 13)),
);

const openDownloadModal = async (
  params: Framer.DownloadModalParams,
  options: Parameters<typeof renderModalOpener>[2] = {},
) => await renderModalOpener(() => Framer.useDownloadModal(), [params], options);

// Waits for the Download button to enable, and returns it.
const findEnabledDownload = async (): Promise<HTMLElement> =>
  await waitFor(() => {
    const btn = findButton("Download");
    expect(btn.className).not.toContain("lyra--disabled");
    return btn;
  });

describe("useDownloadModal", () => {
  describe("form step (no client)", () => {
    it("disables the Download button when no channels are selected", async () => {
      await openDownloadModal({
        timeRanges: [TIME_RANGE],
        channels: [],
        name: "My Plot",
      });
      await waitFor(() =>
        expect(findButton("Download").className).toContain("lyra--disabled"),
      );
    });

    it("enables the Download button when channels are preselected", async () => {
      await openDownloadModal({
        timeRanges: [TIME_RANGE],
        channels: [1, 2],
        name: "My Plot",
      });
      await waitFor(() =>
        expect(findButton("Download").className).not.toContain("lyra--disabled"),
      );
    });

    it("shows a range that still runs as ending now", async () => {
      await openDownloadModal({
        timeRanges: [new TimeRange(TimeStamp.seconds(0), TimeStamp.MAX)],
        channels: [],
        name: "My Plot",
      });
      await waitFor(() => expect(document.body.textContent).toMatch(/To\s*Today/));
    });

    it("shows a range that has not started as starting now", async () => {
      await openDownloadModal({
        timeRanges: [new TimeRange(TimeStamp.MAX, TimeStamp.MAX)],
        channels: [],
        name: "My Plot",
      });
      await waitFor(() =>
        expect(document.body.textContent).toMatch(/From\s*Today.*To\s*Today/),
      );
    });

    it("lets the user edit one time range", async () => {
      await openDownloadModal({
        timeRanges: [MARCH_RANGE],
        channels: [],
        name: "My Plot",
      });
      await waitFor(() => expect(screen.getAllByText("Mar 5, 2020")).toHaveLength(2));
      for (const day of screen.getAllByText("Mar 5, 2020"))
        expect(day.closest("button")?.className).not.toContain("lyra-btn--preview");
    });

    it("lists several time ranges in time order with no edit", async () => {
      await openDownloadModal({
        timeRanges: [JULY_RANGE, MARCH_RANGE],
        channels: [],
        name: "My Plot",
      });
      await waitFor(() =>
        expect(document.body.textContent).toMatch(
          new RegExp(
            String.raw`From\s*Mar 5, 2020\s*12:00.*To\s*Mar 5, 2020\s*13:00.*` +
              String.raw`Jul 9, 2020\s*12:00.*Jul 9, 2020\s*13:00`,
          ),
        ),
      );
      expect(screen.getAllByText("From")).toHaveLength(1);
      for (const day of [
        ...screen.getAllByText("Mar 5, 2020"),
        ...screen.getAllByText("Jul 9, 2020"),
      ])
        expect(day.closest("button")?.className).toContain("lyra-btn--preview");
    });

    describe("card of the time ranges", () => {
      const openAt = async (
        width: number,
        height: number,
        timeRanges: TimeRange[],
      ): Promise<HTMLElement> => {
        await resizePage(width, height);
        await openDownloadModal({ timeRanges, channels: [], name: "My Plot" });
        return (await screen.findByText("Download data for My Plot")).parentElement!;
      };

      it("scrolls when its time ranges outgrow it", async () => {
        const card = await openAt(1280, 800, Array<TimeRange>(40).fill(MARCH_RANGE));
        expect(card.scrollHeight).toBeGreaterThan(card.clientHeight);
        expect(getComputedStyle(card).overflowY).toBe("auto");
      });

      it("stays whole in a small window, where the cards scroll together", async () => {
        const card = await openAt(800, 500, [MARCH_RANGE]);
        expect(card.scrollHeight).toBe(card.clientHeight);
        const cards = card.parentElement!;
        expect(cards.scrollHeight).toBeGreaterThan(cards.clientHeight);
      });
    });

    it("keeps the modal open when the download fails without a client", async () => {
      await openDownloadModal({
        timeRanges: [TIME_RANGE],
        channels: [1, 2],
        name: "My Plot",
      });
      const button = await findEnabledDownload();
      await act(async () => {
        fireEvent.click(button);
      });
      expect(findButton("Download")).toBeTruthy();
    });

    describe("slow download warning", () => {
      const openModal = async () => {
        await openDownloadModal({
          timeRanges: [TIME_RANGE],
          channels: [1],
          name: "My Plot",
        });
        await screen.findByText("Download data for My Plot");
      };
      afterEach(() => {
        mocks.engine = "web";
      });

      it("is hidden when the browser has a save picker", async () => {
        installSaveFilePicker(async () => fakeSaveFileHandle("My Plot.csv"));
        try {
          await openModal();
          expect(screen.queryByText(SLOW_DOWNLOAD_WARNING)).toBeNull();
        } finally {
          removeSaveFilePicker();
        }
      });

      it("is hidden in Tauri", async () => {
        hideSaveFilePicker();
        mocks.engine = "tauri";
        await openModal();
        expect(screen.queryByText(SLOW_DOWNLOAD_WARNING)).toBeNull();
      });

      it("is shown when the download loads the file into memory", async () => {
        hideSaveFilePicker();
        await openModal();
        expect(screen.getByText(SLOW_DOWNLOAD_WARNING)).toBeTruthy();
      });

      it("asks for HTTPS when the page is not a secure context", async () => {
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
        await openModal();
        expect(screen.getByText(INSECURE_DOWNLOAD_WARNING)).toBeTruthy();
        expect(screen.queryByText(SLOW_DOWNLOAD_WARNING)).toBeNull();
      });
    });
  });

  describe("with test client", () => {
    // Creates a stored float64 channel.
    const createChannels = async () => {
      const client = createTestClient();
      const suffix = id.create().replace(/-/g, "_");
      const dataCh = await client.channels.create({
        name: `csv_dl_data_${suffix}`,
        dataType: DataType.FLOAT64,
      });
      return { client, dataCh };
    };

    let downloads: CapturedDownloads;
    beforeEach(() => {
      downloads = captureBrowserDownloads();
    });
    afterEach(() => {
      vi.restoreAllMocks();
    });

    it("reads the selected channels, downloads their data as CSV, and closes", async () => {
      const { client, dataCh } = await createChannels();
      const timestamps = Array.from({ length: 5 }, (_, i) => TimeStamp.seconds(i + 1));
      await client.write(TimeStamp.seconds(1), {
        time: timestamps,
        [dataCh.key]: [1, 2, 3, 4, 5],
      });

      await openDownloadModal(
        {
          timeRanges: [new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(6))],
          channels: [dataCh.key],
          name: "export",
        },
        { client },
      );
      const downloadButton = await findEnabledDownload();
      await act(async () => {
        fireEvent.click(downloadButton);
      });

      await waitFor(() => expect(downloads.anchors).toHaveLength(1));
      expect(downloads.anchors[0].download).toEqual("export.csv");

      const text = await downloads.blobs[0].text();
      const rows = text.trim().split("\n");
      expect(rows).toHaveLength(6);
      expect(rows[0]).toContain(dataCh.name);
      expect(rows.slice(1).map((r) => Number(r.split(",").at(-1)))).toEqual([
        1, 2, 3, 4, 5,
      ]);

      await waitFor(() =>
        expect(screen.queryByText("Download data for export")).toBeNull(),
      );
    });

    it("downloads the data as TDMS when the user picks TDMS", async () => {
      const { client, dataCh } = await createChannels();
      const timestamps = Array.from({ length: 3 }, (_, i) => TimeStamp.seconds(i + 1));
      await client.write(TimeStamp.seconds(1), {
        time: timestamps,
        [dataCh.key]: [1, 2, 3],
      });
      await openDownloadModal(
        {
          timeRanges: [new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(4))],
          channels: [dataCh.key],
          name: "export",
        },
        { client },
      );
      fireEvent.click(await screen.findByText("TDMS"));
      const downloadButton = await findEnabledDownload();
      await act(async () => {
        fireEvent.click(downloadButton);
      });
      await waitFor(() => expect(downloads.anchors).toHaveLength(1));
      expect(downloads.anchors[0].download).toEqual("export.tdms");
      const text = await downloads.blobs[0].text();
      // Each TDMS segment starts with the TDSm tag, and names the channel in its paths.
      expect(text.startsWith("TDSm")).toBe(true);
      expect(text).toContain(dataCh.name);
    });

    it("reads only the samples inside each of several time ranges", async () => {
      const { client, dataCh } = await createChannels();
      const timestamps = Array.from({ length: 8 }, (_, i) => TimeStamp.seconds(i + 1));
      await client.write(TimeStamp.seconds(1), {
        time: timestamps,
        [dataCh.key]: [1, 2, 3, 4, 5, 6, 7, 8],
      });
      await openDownloadModal(
        {
          timeRanges: [
            new TimeRange(TimeStamp.seconds(6), TimeStamp.seconds(8)),
            new TimeRange(TimeStamp.seconds(1), TimeStamp.seconds(3)),
          ],
          channels: [dataCh.key],
          name: "ranges",
        },
        { client },
      );
      const downloadButton = await findEnabledDownload();
      await act(async () => {
        fireEvent.click(downloadButton);
      });
      await waitFor(() => expect(downloads.blobs).toHaveLength(1));
      const rows = (await downloads.blobs[0].text()).trim().split("\n");
      expect(rows[0]).toEqual(`time,${dataCh.name}`);
      expect(rows.slice(1).map((r) => Number(r.split(",").at(-1)))).toEqual([
        1, 2, 6, 7,
      ]);
    });

    it("reads every sample of a range that still runs up to the download", async () => {
      const { client, dataCh } = await createChannels();
      // A float of this start rounds up past it.
      const start = new TimeStamp((TimeStamp.now().valueOf() / 256n) * 256n + 200n);
      await client.write(start, { time: [start], [dataCh.key]: [1] });
      await openDownloadModal(
        {
          timeRanges: [new TimeRange(start, TimeStamp.MAX)],
          channels: [dataCh.key],
          name: "running",
        },
        { client },
      );
      const downloadButton = await findEnabledDownload();
      const late = TimeStamp.now().add(TimeSpan.SECOND);
      await client.write(late, { time: [late], [dataCh.key]: [2] });
      await act(async () => {
        fireEvent.click(downloadButton);
      });
      await waitFor(() => expect(downloads.blobs).toHaveLength(1));
      const rows = (await downloads.blobs[0].text()).trim().split("\n");
      expect(rows.slice(1).map((r) => Number(r.split(",").at(-1)))).toEqual([1, 2]);
    });

    it("keeps what the user takes out of a folder when a channel joins it", async () => {
      const client = createTestClient();
      const folder = await client.groups.create({
        name: uniqueName("folder"),
        scope: "channel",
      });
      const [kept, taken] = await client.channels.create(
        ["kept", "taken"].map((name) => ({
          name: uniqueName(name),
          dataType: DataType.FLOAT64,
          group: folder.key,
        })),
      );
      await client.write(TimeStamp.seconds(1), {
        time: [TimeStamp.seconds(1)],
        [kept.key]: [1],
        [taken.key]: [2],
      });
      await openDownloadModal(
        { timeRanges: [TIME_RANGE], folders: [folder.key], name: folder.name },
        { client },
      );
      expect(await screen.findByText("2 selected")).toBeTruthy();
      await searchChooser(taken.name);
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
      const downloadButton = await findEnabledDownload();
      await act(async () => {
        fireEvent.click(downloadButton);
      });
      await waitFor(() => expect(downloads.blobs).toHaveLength(1));
      const [header, ...rows] = (await downloads.blobs[0].text()).trim().split("\n");
      expect(header).toEqual(`time,${kept.name}`);
      expect(rows).toHaveLength(1);
    });

    it("starts with no channels for an empty folder", async () => {
      const client = createTestClient();
      const folder = await client.groups.create({
        name: uniqueName("empty"),
        scope: "channel",
      });
      await openDownloadModal(
        { timeRanges: [TIME_RANGE], folders: [folder.key], name: folder.name },
        { client },
      );
      expect(await screen.findByText("Nothing selected")).toBeTruthy();
      expect(findButton("Download").className).toContain("lyra--disabled");
    });

    it("lists stored and calculated channels, and no video or other virtual channel", async () => {
      const client = createTestClient();
      const prefix = uniqueName("csv_dl_list");
      const [data, video] = await client.channels.create([
        {
          name: `${prefix}_data`,
          dataType: DataType.FLOAT64,
        },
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
      await openDownloadModal(
        { timeRanges: [TIME_RANGE], channels: [], name: "export" },
        { client },
      );
      await searchChooser(prefix);
      const check = (name: string) => ({ name: `Select ${name}` });
      expect(await screen.findByRole("checkbox", check(data.name))).toBeTruthy();
      expect(screen.getByRole("checkbox", check(calculated.name))).toBeTruthy();
      expect(screen.queryByRole("checkbox", check(plain.name))).toBeNull();
      expect(screen.queryByRole("checkbox", check(video.name))).toBeNull();
    });
  });
});
