// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type channel,
  DataType,
  lineplot,
  type Synnax,
  type text,
} from "@synnaxlabs/client";
import { newCalculatedChannel, RoleClients } from "@synnaxlabs/client/testutil";
import {
  dynamicWindow,
  id,
  staticWindow,
  TimeRange,
  TimeSpan,
  TimeStamp,
  uuid,
  type Window,
} from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  client,
  createChannelIn,
  createPreloadedState,
  renderLinePlot,
} from "@/feature/lineplot/testutil";
import { Toolbar } from "@/feature/lineplot/toolbar";
import { findDownloadDialog, listedTimes } from "@/platform/framer/testutil";
import { findButton, getSwitch } from "@/platform/modals/testutil";
import { Session } from "@/session";
import { documentIn } from "@/session/window/testutil";
import {
  captureBrowserDownloads,
  findIconButton,
  getIconButton,
  getIconButtons,
  getInputItem,
  getLabeledInput,
} from "@/testutil";

const roles = new RoleClients(client);

const renderToolbar = async (linePlot: Partial<lineplot.New> = {}, as?: Synnax) => {
  const name = linePlot.name ?? uniqueName("plot");
  return {
    name,
    ...(await renderLinePlot(Toolbar, {
      linePlot: { ...linePlot, name },
      preloadedState: (key) => createPreloadedState(key),
      as,
    })),
  };
};

const FIXED: lineplot.New["ranges"] = [
  {
    variant: "window",
    window: staticWindow(
      new TimeRange(TimeStamp.now().sub(TimeSpan.minutes(5)), TimeStamp.now()),
    ),
  },
];

describe("lineplot/toolbar/Toolbar", () => {
  it("switches tabs and records the active tab in the session store", async () => {
    const { key, store } = await renderToolbar();
    fireEvent.click(await screen.findByText("Axes"));
    expect(await screen.findByText("Lower bound")).toBeDefined();
    expect(
      documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.toolbar.activeTab,
    ).toBe("axes");
    fireEvent.click(screen.getByText("Data"));
    expect(await screen.findByText("Y2")).toBeDefined();
    expect(
      documentIn(store.getState()[Session.LinePlot.SLICE_NAME], key)?.toolbar.activeTab,
    ).toBe("data");
  });

  it("keeps the width of the axis fields while a bound shows its error", async () => {
    await renderToolbar();
    fireEvent.click(await screen.findByText("Axes"));
    await screen.findByText("Lower bound");
    const widths = (): number[] =>
      ["Lower bound", "Upper bound", "Tick spacing"].map(
        (label) => getInputItem(label).getBoundingClientRect().width,
      );
    const commit = (label: string, value: string): void => {
      const input = getLabeledInput(label);
      fireEvent.change(input, { target: { value } });
      fireEvent.blur(input);
    };
    commit("Lower bound", "100");
    await findIconButton(getInputItem("Lower bound"), "auto");
    const before = widths();
    expect(Math.min(...before)).toBeGreaterThan(0);
    commit("Upper bound", "0");
    await screen.findByText("Upper bound must be above the lower bound");
    expect(widths()).toEqual(before);
  });

  it("shows the lines empty state when no lines are plotted", async () => {
    await renderToolbar();
    fireEvent.click(await screen.findByText("Lines"));
    expect(await screen.findByText(/No lines plotted/)).toBeDefined();
  });

  it("opens the download modal for the plot", async () => {
    const { result } = await renderToolbar();
    await screen.findByText("Data");
    fireEvent.click(getIconButton(result.container, "download-data"));
    await findDownloadDialog();
  });

  it("hides the download in relative time", async () => {
    const { result } = await renderToolbar({ ranges: FIXED });
    await screen.findByText("Data");
    expect(getIconButtons(result.container, "download-data")).toHaveLength(1);
    fireEvent.click(screen.getByText("Relative"));
    await waitFor(() =>
      expect(getIconButtons(result.container, "download-data")).toEqual([]),
    );
  });

  describe("download", () => {
    afterEach(() => {
      vi.restoreAllMocks();
    });

    // Creates a channel whose five samples stopped an hour ago, outside a 30 s window
    // that ends at the clock. Each sample sits offset ns past a multiple of 256 ns, the
    // float step near now. At 1 ns, an end 1 ns past the last sample rounds below it as
    // a float. At 200 ns, a start at the first sample rounds above it.
    const createStopped = async (
      suffix: string,
      offset = 1n,
    ): Promise<{ data: channel.Channel; start: TimeStamp }> => {
      const [data] = await client.channels.create([
        {
          name: `toolbar_csv_data_${suffix}`,
          dataType: DataType.FLOAT64,
        },
      ]);
      const hourAgo = TimeStamp.now().sub(TimeSpan.hours(1)).valueOf();
      const start = new TimeStamp(hourAgo - (hourAgo % 256n) + offset);
      await client.write(start, {
        time: Array.from({ length: 5 }, (_, i) => start.add(TimeSpan.seconds(i))),
        [data.key]: [1, 2, 3, 4, 5],
      });
      return { data, start };
    };

    // Opens the download of a plot of the channels over the windows, after it
    // deletes the removed channel. Returns its Download button once it is enabled.
    const openDownload = async (
      channels: channel.Key[],
      windows: Window[] = [dynamicWindow(TimeSpan.seconds(30))],
      plotState: Partial<Session.LinePlot.State> = {},
      removed?: channel.Key,
    ): Promise<HTMLElement> => {
      const key = uuid.create();
      const lines = channels.map((yChannel) => {
        const line = { yAxis: "y1" as const, yChannel, xChannel: 0 };
        return { key: lineplot.lineKey(key, line), ...line };
      });
      const { result } = await renderLinePlot(Toolbar, {
        linePlot: {
          key,
          name: uniqueName("plot"),
          channels: { y1: channels },
          lines,
          ranges: windows.map((window) => ({ variant: "window" as const, window })),
        },
        preloadedState: (key) => createPreloadedState(key, plotState),
      });
      await screen.findByText("Data");
      if (removed != null) {
        await client.channels.delete(removed);
        await screen.findByText("Deleted channel");
      }
      fireEvent.click(getIconButton(result.container, "download-data"));
      return await waitFor(() => {
        const button = findButton("Download");
        expect(button.className).not.toContain("lyra--disabled");
        return button;
      });
    };

    it("should end a live window at the newest sample of the plot's channels", async () => {
      const downloads = captureBrowserDownloads();
      const { data } = await createStopped(id.create().replace(/-/g, "_"));
      const download = await openDownload([data.key]);
      await act(async () => {
        fireEvent.click(download);
      });
      await waitFor(() => expect(downloads.blobs).toHaveLength(1));
      const rows = (await downloads.blobs[0].text()).trim().split("\n").slice(1);
      expect(rows.map((r) => Number(r.split(",").at(-1)))).toEqual([1, 2, 3, 4, 5]);
    });

    it.each([
      ["a live window", (_: TimeStamp) => dynamicWindow(TimeSpan.seconds(30))],
      [
        "a fixed range",
        (start: TimeStamp) =>
          staticWindow(new TimeRange(start, start.add(TimeSpan.minutes(1)))),
      ],
    ])("should leave a deleted channel out of %s", async (_, windowAt) => {
      const downloads = captureBrowserDownloads();
      const { data, start } = await createStopped(id.create().replace(/-/g, "_"), 200n);
      const removed = await createStopped(id.create().replace(/-/g, "_"));
      const download = await openDownload(
        [data.key, removed.data.key],
        [windowAt(start)],
        {},
        removed.data.key,
      );
      await act(async () => {
        fireEvent.click(download);
      });
      await waitFor(() => expect(downloads.blobs).toHaveLength(1));
      const [header, ...rows] = (await downloads.blobs[0].text()).trim().split("\n");
      expect(header).toContain(data.handle);
      expect(header).not.toContain(removed.data.handle);
      expect(rows.map((r) => Number(r.split(",").at(-1)))).toEqual([1, 2, 3, 4, 5]);
    });

    it("should read the first sample of a range that starts at it", async () => {
      const downloads = captureBrowserDownloads();
      const { data, start } = await createStopped(id.create().replace(/-/g, "_"), 200n);
      const range = new TimeRange(start, start.add(TimeSpan.minutes(1)));
      const download = await openDownload([data.key], [staticWindow(range)]);
      await act(async () => {
        fireEvent.click(download);
      });
      await waitFor(() => expect(downloads.blobs).toHaveLength(1));
      const rows = (await downloads.blobs[0].text()).trim().split("\n").slice(1);
      expect(rows.map((r) => Number(r.split(",").at(-1)))).toEqual([1, 2, 3, 4, 5]);
    });

    // The hour from 12:00 on the fifth of month in 2020.
    const hourOf = (month: number) =>
      new TimeRange(
        new TimeStamp(new Date(2020, month, 5, 12)),
        new TimeStamp(new Date(2020, month, 5, 13)),
      );
    const at = (month: number) => staticWindow(hourOf(month));

    it("should download one span for each range a plot shows apart", async () => {
      const { data } = await createStopped(id.create().replace(/-/g, "_"));
      await openDownload([data.key], [at(6), at(2)]);
      expect(listedTimes()).toHaveLength(2);
      // Each span ends at its range and a margin.
      expect(document.body.textContent).toMatch(
        /Mar 5, 2020\s*12:00.*13:0\d.*Jul 5, 2020\s*11:5\d.*13:00/,
      );
    });

    it("should download one span across a break the plot opened", async () => {
      const { data } = await createStopped(id.create().replace(/-/g, "_"));
      const { lower, upper } = hourOf(2).numericBounds;
      // The gap after a range starts at its end and a margin of 5% of its span.
      const open = [upper + (upper - lower) * 0.05];
      await openDownload([data.key], [at(6), at(2)], {
        breaks: { hidden: false, open },
      });
      expect(listedTimes()).toHaveLength(0);
      expect(document.body.textContent).toMatch(
        /Mar 5, 2020\s*12:00.*Jul 5, 2020\s*13:00/,
      );
    });

    it("should download one span over every range while breaks are hidden", async () => {
      const { data } = await createStopped(id.create().replace(/-/g, "_"));
      await openDownload([data.key], [at(6), at(2)], {
        breaks: { hidden: true, open: [] },
      });
      expect(listedTimes()).toHaveLength(0);
      expect(document.body.textContent).toMatch(
        /Mar 5, 2020\s*12:00.*Jul 5, 2020\s*13:00/,
      );
    });

    it("should give a live window no margin after its newest sample", async () => {
      const suffix = id.create().replace(/-/g, "_");
      const [data] = await client.channels.create([
        {
          name: `toolbar_csv_data_${suffix}`,
          dataType: DataType.FLOAT64,
        },
      ]);
      // The live window ends at the newest sample, 2 minutes from now. A planned range
      // starts a minute after it. The plot shows the two apart, so the download does
      // too.
      const now = TimeStamp.now();
      const at = (minutes: number) => now.add(TimeSpan.minutes(minutes));
      await client.write(at(-30), {
        time: [at(-30), at(2)],
        [data.key]: [1, 2],
      });
      const planned = staticWindow(new TimeRange(at(3), at(63)));
      await openDownload([data.key], [dynamicWindow(TimeSpan.minutes(40)), planned]);
      expect(listedTimes()).toHaveLength(2);
    });

    it("should open the download of a plot with a calculation over virtual channels", async () => {
      const suffix = id.create().replace(/-/g, "_");
      const { data } = await createStopped(suffix);
      const source = await client.channels.create({
        name: `toolbar_csv_virtual_${suffix}`,
        dataType: DataType.FLOAT32,
        virtual: true,
      });
      const calculated = await newCalculatedChannel(
        client,
        `return ${source.handle} * 2`,
        `toolbar_csv_calculated_${suffix}`,
      );
      const download = await openDownload([data.key, calculated.key]);
      expect(download.className).not.toContain("lyra--disabled");
    });
  });

  it("persists the text style that an axis label takes", async () => {
    const { key } = await renderToolbar();
    const heading = await client.textStyles.retrieve({ name: "Heading" });
    fireEvent.click(await screen.findByText("Axes"));
    fireEvent.click(await screen.findByRole("button", { name: "Label style Note" }));
    fireEvent.click(await screen.findByRole("option", { name: "Heading" }));
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.axes.x1.labelStyle).toEqual({ type: "named", key: heading.key });
    });
  });

  it("keeps the color of the style when the title takes a size of its own", async () => {
    const color: NonNullable<text.Style["color"]> = {
      type: "fixed",
      value: [255, 0, 0, 255],
    };
    const style = await client.textStyles.create({
      name: uniqueName("style"),
      size: 18,
      weight: 700,
      color,
    });
    const named: text.Ref = { type: "named", key: style.key };
    const { key } = await renderToolbar({ title: { textStyle: named } });
    fireEvent.click(await screen.findByText("Properties"));
    const trigger = await screen.findByRole("button", {
      name: `Title style ${style.name}`,
    });
    fireEvent.click(trigger);
    fireEvent.click(await screen.findByText("Custom"));
    const size = await screen.findByRole("textbox", { name: "Size" });
    fireEvent.change(size, { target: { value: "22" } });
    fireEvent.blur(size);
    const title = async (): Promise<lineplot.Title> =>
      (await client.linePlots.retrieve(key)).title;
    await waitFor(async () =>
      expect(await title()).toMatchObject({
        textStyle: { type: "fixed", size: 22, weight: 700 },
        textColor: color,
      }),
    );
  });

  it("renames the plot from the properties tab, without the spaces at the ends", async () => {
    const { key, name } = await renderToolbar();
    fireEvent.click(await screen.findByText("Properties"));
    await screen.findByText("Show title");
    const newName = uniqueName("renamed");
    const input = await waitFor(() => screen.getByDisplayValue(name));
    fireEvent.change(input, { target: { value: ` ${newName} ` } });
    // The title commits on blur, so a keystroke alone must not reach the server.
    await act(async () => {});
    expect((await client.linePlots.retrieve(key)).name).toBe(name);
    fireEvent.blur(input);
    expect(await screen.findByText(newName)).toBeDefined();
    await waitFor(async () => {
      const remote = await client.linePlots.retrieve(key);
      expect(remote.name).toBe(newName);
    });
  });

  it("toggles title visibility from the properties tab", async () => {
    const { key } = await renderToolbar();
    fireEvent.click(await screen.findByText("Properties"));
    await screen.findByText("Show title");
    const titleSwitch = getSwitch("Show title");
    expect(titleSwitch.checked).toBe(false);
    fireEvent.click(titleSwitch);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.title.visible).toBe(true);
    });
    expect(titleSwitch.checked).toBe(true);
  });

  it("converts the bounds and the rules of an axis to a picked unit", async () => {
    const { key: bar } = await createChannelIn("bar");
    const { key } = await renderToolbar({ channels: { y1: [bar] } });
    await client.linePlots.dispatch(key, [
      lineplot.setAxisBounds({
        key: "y1",
        bounds: { lower: 0, upper: 8 },
        manualBounds: { lower: true, upper: true },
      }),
      lineplot.setRule({
        rule: lineplot.ruleZ.parse({
          key: "a",
          label: "Limit",
          axis: "y1",
          position: 6,
        }),
      }),
    ]);
    fireEvent.click(await screen.findByText("Axes"));
    fireEvent.click(await screen.findByText("Y1"));
    fireEvent.click(await screen.findByRole("button", { name: /^Unit / }));
    fireEvent.click(await screen.findByRole("option", { name: /^kPa/ }));
    await expect
      .poll(async () => {
        const { axes, rules } = await client.linePlots.retrieve(key);
        return [axes.y1.units, axes.y1.bounds, rules[0].position];
      })
      .toEqual(["kPa", { lower: 0, upper: 800 }, 600]);
  });

  it("toggles legend visibility from the properties tab", async () => {
    const { key } = await renderToolbar();
    fireEvent.click(await screen.findByText("Properties"));
    await screen.findByText("Show legend");
    const legendSwitch = getSwitch("Show legend");
    expect(legendSwitch.checked).toBe(true);
    fireEvent.click(legendSwitch);
    await waitFor(async () => {
      const plot = await client.linePlots.retrieve(key);
      expect(plot.legend.hidden).toBe(true);
    });
  });
});

describe("lineplot/toolbar/Toolbar permissions", () => {
  it("should withhold the editing tabs from a viewer", async () => {
    const { name } = await renderToolbar(undefined, await roles.get("Viewer"));
    expect(await screen.findByText(name)).toBeTruthy();
    expect(screen.queryByText("Axes")).toBeNull();
    expect(screen.queryByText("Lines")).toBeNull();
    expect(screen.queryByText("Data")).toBeNull();
  });

  it("should withhold the editing controls from a viewer", async () => {
    const { name } = await renderToolbar(undefined, await roles.get("Viewer"));
    expect(await screen.findByText(`${name} is not editable`)).toBeTruthy();
    expect(screen.queryByText("Y2")).toBeNull();
  });
});
