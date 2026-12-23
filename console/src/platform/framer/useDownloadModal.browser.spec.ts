// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import {
  createOldChannels,
  createTestClient,
  newCalculatedChannel,
} from "@synnaxlabs/client/testutil";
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

import { Framer } from "@/platform/framer";
import { findButton, renderModalOpener } from "@/platform/modals/testutil";
import {
  captureBrowserDownloads,
  type CapturedDownloads,
  fakeSaveFileHandle,
  hideSaveFilePicker,
  installSaveFilePicker,
  readBlob,
  removeSaveFilePicker,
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
    // Creates a float64 channel on a new index channel.
    const createChannels = async () => {
      const client = createTestClient();
      const suffix = id.create().replace(/-/g, "_");
      const [indexCh] = await createOldChannels(client, [
        {
          name: `csv_dl_time_${suffix}`,
          dataType: DataType.TIMESTAMP,
          isIndex: true,
        },
      ]);
      const [dataCh] = await createOldChannels(client, [
        {
          name: `csv_dl_data_${suffix}`,
          dataType: DataType.FLOAT64,
          index: indexCh.key,
        },
      ]);
      return { client, indexCh, dataCh };
    };

    let downloads: CapturedDownloads;
    beforeEach(() => {
      downloads = captureBrowserDownloads();
    });
    afterEach(() => {
      vi.restoreAllMocks();
    });

    it("reads the selected channels, downloads their data as CSV, and closes", async () => {
      const { client, indexCh, dataCh } = await createChannels();
      const timestamps = Array.from({ length: 5 }, (_, i) => TimeStamp.seconds(i + 1));
      await client.write(TimeStamp.seconds(1), {
        [indexCh.key]: timestamps,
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

      const text = await readBlob(downloads.blobs[0]);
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
      const { client, indexCh, dataCh } = await createChannels();
      const timestamps = Array.from({ length: 3 }, (_, i) => TimeStamp.seconds(i + 1));
      await client.write(TimeStamp.seconds(1), {
        [indexCh.key]: timestamps,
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
      const text = await readBlob(downloads.blobs[0]);
      // Each TDMS segment starts with the TDSm tag, and names the channel in its paths.
      expect(text.startsWith("TDSm")).toBe(true);
      expect(text).toContain(dataCh.name);
    });

    it("reads only the samples inside each of several time ranges", async () => {
      const { client, indexCh, dataCh } = await createChannels();
      const timestamps = Array.from({ length: 8 }, (_, i) => TimeStamp.seconds(i + 1));
      await client.write(TimeStamp.seconds(1), {
        [indexCh.key]: timestamps,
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
      const rows = (await readBlob(downloads.blobs[0])).trim().split("\n");
      expect(rows[0]).toEqual(`time,${dataCh.name}`);
      expect(rows.slice(1).map((r) => Number(r.split(",").at(-1)))).toEqual([
        1, 2, 6, 7,
      ]);
    });

    it("reads every sample of a range that still runs up to the download", async () => {
      const { client, indexCh, dataCh } = await createChannels();
      // A float of this start rounds up past it.
      const start = new TimeStamp((TimeStamp.now().valueOf() / 256n) * 256n + 200n);
      await client.write(start, { [indexCh.key]: [start], [dataCh.key]: [1] });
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
      await client.write(late, { [indexCh.key]: [late], [dataCh.key]: [2] });
      await act(async () => {
        fireEvent.click(downloadButton);
      });
      await waitFor(() => expect(downloads.blobs).toHaveLength(1));
      const rows = (await readBlob(downloads.blobs[0])).trim().split("\n");
      expect(rows.slice(1).map((r) => Number(r.split(",").at(-1)))).toEqual([1, 2]);
    });

    it("lists stored and calculated channels, and no other virtual channel", async () => {
      const client = createTestClient();
      const prefix = uniqueName("csv_dl_list");
      const [index] = await createOldChannels(client, [
        {
          name: `${prefix}_time`,
          dataType: DataType.TIMESTAMP,
          isIndex: true,
        },
      ]);
      const [data] = await createOldChannels(client, [
        {
          name: `${prefix}_data`,
          dataType: DataType.FLOAT64,
          index: index.key,
        },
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
      fireEvent.click(await screen.findByText("Select channels to download"));
      fireEvent.change(await screen.findByPlaceholderText("Search channels..."), {
        target: { value: prefix },
      });
      expect(await screen.findByText(data.name)).toBeTruthy();
      expect(await screen.findByText(calculated.name)).toBeTruthy();
      expect(screen.queryByText(plain.name)).toBeNull();
    });
  });
});
