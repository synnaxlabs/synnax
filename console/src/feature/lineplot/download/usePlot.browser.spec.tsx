// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { newStoredChannel } from "@synnaxlabs/client/testutil";
import { Panel } from "@synnaxlabs/pluto";
import {
  dynamicWindow,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
} from "@synnaxlabs/x";
import { fireEvent, screen, within } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Download } from "@/feature/lineplot/download";
import {
  client,
  createPreloadedState,
  renderLinePlot,
} from "@/feature/lineplot/testutil";
import { findDownloadDialog } from "@/platform/framer/testutil";

const DownloadButton = (): ReactElement => {
  const { key } = Panel.useTabResource();
  const download = Download.usePlot(key);
  return <button onClick={() => download()}>Download plot</button>;
};

describe("Download.usePlot", () => {
  it.each([false, true])(
    "should start with the last hour for a plot with no ranges when breaks hidden is %s",
    async (hidden) => {
      await renderLinePlot(DownloadButton, {
        linePlot: { ranges: [] },
        preloadedState: (key) =>
          createPreloadedState(key, { breaks: { hidden, open: [] } }),
      });
      fireEvent.click(screen.getByRole("button", { name: "Download plot" }));
      const dialog = await findDownloadDialog();
      expect(within(dialog).getByText("Other")).toBeTruthy();
    },
  );

  const hourFrom = (hour: number): TimeRange =>
    new TimeRange(
      new TimeStamp(new Date(2020, 7, 23, hour)),
      new TimeStamp(new Date(2020, 7, 23, hour + 1)),
    );
  const { lower, upper } = hourFrom(9).numericBounds;
  // The gap after a range starts at its end and a margin of 5% of its span.
  const gap = upper + (upper - lower) * 0.05;

  it.each([
    { state: "hidden", breaks: { hidden: true, open: [] } },
    { state: "open", breaks: { hidden: false, open: [gap] } },
  ])(
    "should start with each range apart in relative time when the breaks are $state",
    async ({ breaks }) => {
      await renderLinePlot(DownloadButton, {
        linePlot: {
          ranges: [
            staticWindow(hourFrom(9)),
            dynamicWindow(TimeSpan.minutes(5)),
            staticWindow(hourFrom(11)),
          ].map((window) => ({ variant: "window", window })),
          axes: { x1: { key: "x1", kind: { type: "time", mode: "relative" } } },
        },
        preloadedState: (key) => createPreloadedState(key, { breaks }),
      });
      fireEvent.click(screen.getByRole("button", { name: "Download plot" }));
      const dialog = await findDownloadDialog();
      expect(await within(dialog).findByText("2 times")).toBeTruthy();
      expect(dialog.textContent).toMatch(
        /Aug 23, 2020 09:00:00.*10:00:00.*Aug 23, 2020 11:00:00.*12:00:00/,
      );
    },
  );

  it("should not wait for the newest sample in relative time", async () => {
    const data = await newStoredChannel(client);
    vi.spyOn(client, "readLatest").mockRejectedValue(new Error("no answer"));
    onTestFinished(() => void vi.restoreAllMocks());
    await renderLinePlot(DownloadButton, {
      linePlot: {
        channels: { y1: [data.key] },
        ranges: [{ variant: "window", window: dynamicWindow(TimeSpan.minutes(5)) }],
        axes: { x1: { key: "x1", kind: { type: "time", mode: "relative" } } },
      },
      preloadedState: (key) => createPreloadedState(key),
    });
    fireEvent.click(screen.getByRole("button", { name: "Download plot" }));
    expect(await findDownloadDialog()).toBeDefined();
  });
});
